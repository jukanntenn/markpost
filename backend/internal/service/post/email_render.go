package post

import (
	"bytes"
	"encoding/base64"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"markpost/internal/domain/post"

	"github.com/jhillyerd/enmime/v2"
	"github.com/microcosm-cc/bluemonday"
	xhtml "golang.org/x/net/html"
)

// maxInlineImageBytes caps one inline image inlined as a data URI; a larger
// one is dropped and the browser shows the image's alt text. maxInlineImageTotal
// caps them per message, which bounds the page.
const (
	maxInlineImageBytes = 256 << 10
	maxInlineImageTotal = 2 << 20
)

// emailFrameCSP is the policy of the document inside the page's frame. It
// inherits the page's policy and tightens it: a message needs nothing but its
// own styles and its own and remote images.
const emailFrameCSP = "default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; " +
	"script-src 'none'; form-action 'none'; base-uri 'none'"

// RenderedEmail is an email post prepared for its page: the header fields the
// page shows, and the message as the page's sandboxed frame displays it.
type RenderedEmail struct {
	Subject     string
	FromName    string
	FromAddress string
	ToAddrs     string
	CcAddrs     string
	SentAt      *time.Time
	MessageID   string
	// Document is the sanitized message, complete with its own styles, for
	// the frame's srcdoc.
	Document string
}

// renderEmail prepares an email post's page data. The stored message is parsed
// here rather than at ingest, so the page is always what the running build's
// sanitizer makes of it. A message that no longer parses still gets its page,
// saying so above the download of the original.
func (s *Service) renderEmail(e *post.Email) (*RenderedEmail, error) {
	r := &RenderedEmail{
		Subject:     e.Subject,
		FromName:    e.FromName,
		FromAddress: e.FromAddress,
		ToAddrs:     e.ToAddrs,
		CcAddrs:     e.CcAddrs,
		SentAt:      e.SentAt,
		MessageID:   e.MessageID,
	}
	env, err := readEnvelope(e.RawMIME)
	if err != nil {
		r.Document = emailDocument(emailUnrenderableNotice, "", emailSheetTheme)
		return r, nil
	}
	if strings.TrimSpace(env.HTML) != "" {
		body, css, sheet := s.prepareEmailHTML(env.HTML, inlineCIDIndex(env))
		if strings.TrimSpace(body) != "" {
			r.Document = emailDocument(body, css, sheet)
			return r, nil
		}
	}
	if strings.TrimSpace(env.Text) == "" {
		r.Document = emailDocument(emailEmptyNotice, "", emailSheetTheme)
		return r, nil
	}
	r.Document = emailDocument(
		`<pre class="mp-plain">`+html.EscapeString(normalizeLineBreaks(env.Text))+`</pre>`,
		emailPlainCSS,
		emailSheetTheme,
	)
	return r, nil
}

// The frame's document carries the sheet itself, ahead of the message's own
// styles, so a message that paints its own still wins. The message is set
// from where the header above it starts, and in the system's type, so a
// message that names no font is not set in the browser's serif. The sheet is
// the card the page lays the message on, in the viewer's theme — for a
// message carried into it, one that brings the theme itself, and markpost's
// own text — unless the message is shown as written: that one lies on light
// paper in both themes, and in the dark theme the paper shows against the
// card, so it is inset.
const (
	emailUnrenderableNotice = `<p class="mp-notice">This message could not be displayed. The original message is linked with the headers above.</p>`
	emailEmptyNotice        = `<p class="mp-notice">This message has no displayable content.</p>`
	emailSheetFont          = `font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif`
	// Each colour is written twice: what a style sheet without light-dark()
	// keeps, then the theme's pair. The backgrounds are post.css's --paper.
	emailSheetTheme = `html{color-scheme:light dark}body{margin:0;padding:16px 0;` +
		`background-color:#f5f5f4;background-color:light-dark(#f5f5f4,oklch(0.205 0.004 49));` +
		`color:#1c1917;color:light-dark(#1c1917,oklch(0.985 0.001 106));` + emailSheetFont + `}`
	emailSheetPaper = `html{color-scheme:light}body{margin:0;padding:16px 0;background-color:#f5f5f4;color:#1c1917;` +
		emailSheetFont + `}` +
		`@media (prefers-color-scheme:dark){body{padding:16px 20px}}`
	emailPlainCSS  = `.mp-plain{white-space:pre-wrap;overflow-wrap:anywhere;margin:0;font-size:15px;line-height:1.7}`
	emailNoticeCSS = `.mp-notice{margin:0;font-size:14px;line-height:1.6;` +
		`color:#78716c;color:light-dark(#78716c,oklch(0.709 0.01 49))}`
)

// emailDocument wraps what the frame shows as a complete document: its own
// charset and policy, the sheet, the message's styles, and the message.
func emailDocument(body, css, sheet string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\">")
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="` + html.EscapeString(emailFrameCSP) + `">`)
	b.WriteString("<style>" + sheet + emailNoticeCSS)
	if css = strings.TrimSpace(css); css != "" {
		// The content of <style> is raw text, not markup: rewriting the one
		// sequence that would end the element keeps all of it inside the
		// stylesheet, as CSS the browser discards.
		b.WriteString("\n" + styleCloseRe.ReplaceAllString(css, "/style"))
	}
	b.WriteString("</style></head><body>" + body + "</body></html>")
	return b.String()
}

// styleCloseRe matches a </style> that would end the element early.
var styleCloseRe = regexp.MustCompile(`(?i)</style`)

// prepareEmailHTML readies a message's HTML part for the frame: its <style>
// blocks are moved out for the frame document to house, its cid: image
// references are pointed at the message's own inline parts, and the sanitizer
// runs over what is left. Then its colours are carried into the theme where
// the carry can read them — after the sanitizer, because what the carry
// writes is markpost's, not the message's, for the sanitizer to read. It
// returns the message, its style sheet and the sheet it lies on. Markup the
// HTML parser refuses — it bounds the element nesting it will open at 512 —
// yields nothing, and the message falls back to its text part. The same
// bound is what keeps the tree walks here and the renderer's recursion
// shallow.
func (s *Service) prepareEmailHTML(rawHTML string, cids map[string]*enmime.Part) (body, css, sheet string) {
	doc, err := xhtml.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return "", "", emailSheetPaper
	}
	var inlined inlineBudget
	styles := extractStyles(doc, cids, &inlined)
	rewriteCIDReferences(doc, cids, &inlined)
	bodyRule := s.bodyStyles(documentBody(doc))
	css = bodyRule + styles

	var buf bytes.Buffer
	for n := documentBody(doc).FirstChild; n != nil; n = n.NextSibling {
		if err := xhtml.Render(&buf, n); err != nil {
			return "", "", emailSheetPaper
		}
	}
	body = addNoReferrerToImages(s.emailSanitizer.Sanitize(buf.String()))

	sheet = emailSheetPaper
	light, dark := messageColorScheme(doc, css)
	switch {
	case dark || (!light && strings.Contains(strings.ToLower(css), "prefers-color-scheme")):
		// The message brings the theme itself.
		sheet = emailSheetTheme
	case !light:
		if carriedCSS, ok := carryStylesheet(dropLightPage(bodyRule) + styles); ok {
			if carriedBody, ok := carryBody(body); ok {
				body, css, sheet = carriedBody, carriedCSS, emailSheetTheme
			}
		}
	}
	return body, css, sheet
}

// inlineBudget is what a message has left of maxInlineImageTotal.
type inlineBudget int

func (b *inlineBudget) spend(n int) bool {
	if *b+inlineBudget(n) > maxInlineImageTotal {
		return false
	}
	*b += inlineBudget(n)
	return true
}

// inlineCIDIndex maps a message's Content-ID values, lower-cased, to their
// parts. Senders disagree on whether cid: URLs are case-sensitive.
func inlineCIDIndex(env *enmime.Envelope) map[string]*enmime.Part {
	index := make(map[string]*enmime.Part)
	if env.Root == nil {
		return index
	}
	for _, p := range env.Root.DepthMatchAll(func(p *enmime.Part) bool { return p.ContentID != "" }) {
		index[strings.ToLower(p.ContentID)] = p
	}
	return index
}

// resolveCID returns the data URI of the inline image a cid: reference names,
// or "" when the message has no such image, or it is too large to inline.
func resolveCID(ref string, cids map[string]*enmime.Part, budget *inlineBudget) string {
	id := strings.TrimSpace(strings.TrimPrefix(ref, "cid:"))
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	part, ok := cids[strings.ToLower(strings.TrimSpace(id))]
	if !ok || !strings.HasPrefix(part.ContentType, "image/") || len(part.Content) > maxInlineImageBytes {
		return ""
	}
	if !budget.spend(len(part.Content)) {
		return ""
	}
	return "data:" + part.ContentType + ";base64," + base64.StdEncoding.EncodeToString(part.Content)
}

// cidImageAttributes are the attributes that show an image: a cid: reference
// in one is replaced by the message's own inline image. A cid: link is not,
// as it names an image and not a page.
var cidImageAttributes = map[string]bool{"src": true, "background": true}

// linkElements are the elements whose href is a link.
var linkElements = map[string]bool{"a": true, "area": true}

// rewriteCIDReferences points the tree's image references at the message's
// own inline images, and drops what the frame cannot follow: a cid: reference
// naming no inline image, and a link with no scheme to resolve against,
// which would lead into markpost's own origin rather than the message's.
// An in-document fragment link (#section) is kept.
func rewriteCIDReferences(n *xhtml.Node, cids map[string]*enmime.Part, budget *inlineBudget) {
	for i := 0; i < len(n.Attr); {
		attr := n.Attr[i]
		switch {
		case isCIDReference(attr.Val):
			uri := ""
			if cidImageAttributes[attr.Key] {
				uri = resolveCID(attr.Val, cids, budget)
			}
			if uri == "" {
				n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
				continue
			}
			n.Attr[i].Val = uri
		case attr.Key == "href" && linkElements[n.Data] && isBaseless(attr.Val):
			n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
			continue
		}
		i++
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		rewriteCIDReferences(c, cids, budget)
	}
}

// isBaseless reports whether a link would resolve against markpost's origin.
func isBaseless(href string) bool {
	href = strings.TrimSpace(href)
	if strings.HasPrefix(href, "#") {
		return false
	}
	u, err := url.Parse(href)
	return err != nil || u.Scheme == ""
}

// bodyStyles returns the stylesheet rule for what a message sets on its
// <body>, which the frame shows without the element: the table era's bgcolor
// and text attributes, then the style attribute through the same sanitizer as
// any inline style, last, because a style attribute wins over them in a
// browser.
func (s *Service) bodyStyles(body *xhtml.Node) string {
	if body == nil {
		return ""
	}
	var decls []string
	for _, attr := range body.Attr {
		var property string
		switch attr.Key {
		case "bgcolor":
			property = "background-color"
		case "text":
			property = "color"
		default:
			continue
		}
		if emailColorRe.MatchString(attr.Val) {
			decls = append(decls, property+":"+attr.Val)
		}
	}
	for _, attr := range body.Attr {
		if attr.Key == "style" {
			decls = append(decls, slices.DeleteFunc(sanitizedDeclarations(s.emailSanitizer, attr.Val), takesBodyOutOfView)...)
		}
	}
	if len(decls) == 0 {
		return ""
	}
	return "body{" + strings.Join(decls, ";") + "}\n"
}

// bodyOutOfViewProperties are what a style attribute could set on a <body> to
// hide it or lift it out of the flow the frame is sized by. They are left
// behind: a blank frame reads as markpost's failure, not the sender's.
var bodyOutOfViewProperties = map[string]bool{"display": true, "opacity": true, "position": true, "visibility": true}

// takesBodyOutOfView reports whether a style declaration names one of them.
func takesBodyOutOfView(decl string) bool {
	property, _, _ := strings.Cut(decl, ":")
	return bodyOutOfViewProperties[strings.ToLower(strings.TrimSpace(property))]
}

// sanitizedDeclarations runs a style attribute through the policy, on an
// element the policy allows it on, and returns the declarations that survive.
func sanitizedDeclarations(policy *bluemonday.Policy, style string) []string {
	z := xhtml.NewTokenizer(strings.NewReader(policy.Sanitize(`<div style="` + html.EscapeString(style) + `"></div>`)))
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return nil
		case xhtml.StartTagToken:
			_, more := z.TagName()
			for more {
				var key, val []byte
				key, val, more = z.TagAttr()
				if string(key) != "style" {
					continue
				}
				var decls []string
				for decl := range strings.SplitSeq(string(val), ";") {
					if decl = strings.TrimSpace(decl); decl != "" {
						decls = append(decls, decl)
					}
				}
				return decls
			}
		}
	}
}

func isCIDReference(value string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "cid:")
}

// cssCIDRe matches a cid: URL inside a stylesheet up to its closing quote or
// parenthesis, whichever came first, and the opening quote when there is one.
var cssCIDRe = regexp.MustCompile(`(?i)(["']?)cid:([^"');\s]+)`)

// extractStyles removes the tree's <style> elements and returns their CSS.
func extractStyles(n *xhtml.Node, cids map[string]*enmime.Part, budget *inlineBudget) string {
	var sb strings.Builder
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == xhtml.ElementNode && c.Data == "style" {
				sb.WriteString(cssCIDRe.ReplaceAllStringFunc(nodeText(c), func(ref string) string {
					groups := cssCIDRe.FindStringSubmatch(ref)
					// The closing quote or parenthesis is not part of the match.
					return groups[1] + resolveCID(groups[2], cids, budget)
				}))
				sb.WriteByte('\n')
				n.RemoveChild(c)
			} else {
				visit(c)
			}
			c = next
		}
	}
	visit(n)
	return sb.String()
}

// documentBody returns a parsed document's <body>. html.Parse always builds
// one, for a fragment as for a full document.
func documentBody(doc *xhtml.Node) *xhtml.Node {
	var find func(*xhtml.Node) *xhtml.Node
	find = func(n *xhtml.Node) *xhtml.Node {
		if n.Type == xhtml.ElementNode && n.Data == "body" {
			return n
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if found := find(c); found != nil {
				return found
			}
		}
		return nil
	}
	return find(doc)
}

func nodeText(n *xhtml.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

// emailCSSProperties are the CSS properties bluemonday can validate the values
// of (its css/handlers.go at v1.0.27). A declaration naming any other property
// is dropped.
var emailCSSProperties = strings.Fields(`
align-content align-items align-self all animation animation-delay animation-direction
animation-duration animation-fill-mode animation-iteration-count animation-name
animation-play-state animation-timing-function backface-visibility background
background-attachment background-blend-mode background-clip background-color background-image
background-origin background-position background-repeat background-size border border-bottom
border-bottom-color border-bottom-left-radius border-bottom-right-radius border-bottom-style
border-bottom-width border-collapse border-color border-image border-image-outset
border-image-repeat border-image-slice border-image-source border-image-width border-left
border-left-color border-left-style border-left-width border-radius border-right
border-right-color border-right-style border-right-width border-spacing border-style border-top
border-top-color border-top-left-radius border-top-right-radius border-top-style
border-top-width border-width bottom box-decoration-break box-shadow box-sizing break-after
break-before break-inside caption-side caret-color clear clip color column-count column-fill
column-gap column-rule column-rule-color column-rule-style column-rule-width column-span
column-width columns cursor direction display empty-cells filter flex flex-basis flex-direction
flex-flow flex-grow flex-shrink flex-wrap float font font-family font-kerning
font-language-override font-size font-size-adjust font-stretch font-style font-synthesis
font-variant font-variant-caps font-variant-position font-weight grid grid-area
grid-auto-columns grid-auto-flow grid-auto-rows grid-column grid-column-end grid-column-gap
grid-column-start grid-gap grid-row grid-row-end grid-row-gap grid-row-start grid-template
grid-template-areas grid-template-columns grid-template-rows hanging-punctuation height hyphens
image-rendering isolation justify-content left letter-spacing line-break line-height list-style
list-style-image list-style-position list-style-type margin margin-bottom margin-left
margin-right margin-top max-height max-width min-height min-width mix-blend-mode object-fit
object-position opacity order orphans outline outline-color outline-offset outline-style
outline-width overflow overflow-wrap overflow-x overflow-y padding padding-bottom padding-left
padding-right padding-top page-break-after page-break-before page-break-inside perspective
perspective-origin pointer-events position quotes resize right scroll-behavior tab-size
table-layout text-align text-align-last text-combine-upright text-decoration
text-decoration-color text-decoration-line text-decoration-style text-indent text-justify
text-orientation text-overflow text-shadow text-transform top transform transform-origin
transform-style transition transition-delay transition-duration transition-property
transition-timing-function unicode-bidi user-select vertical-align visibility white-space
widows width word-break word-spacing word-wrap writing-mode z-index
`)

var (
	// emailColorRe matches a colour as the table era spelled it: a name or a
	// hex triple.
	emailColorRe = regexp.MustCompile(`(?i)^(#[0-9a-f]{3,8}|[a-z]+)$`)
	// emailImageURLRe matches where an image attribute may point: the web, or
	// the inline image a cid: reference was replaced with.
	emailImageURLRe = regexp.MustCompile(`(?i)^(https?:|data:image/)`)
	// emailFontFaceRe matches a font list, quotes and commas included.
	emailFontFaceRe = regexp.MustCompile(`^[\s\p{L}\p{N}_,'"-]+$`)
)

// newEmailHTMLSanitizer builds the allowlist for a message's HTML part. It
// starts from the post policy and admits what email is written in: inline
// CSS, class attributes for the message's own stylesheet, and the
// presentational attributes of table layouts.
func newEmailHTMLSanitizer() *bluemonday.Policy {
	tableElements := []string{"table", "thead", "tbody", "tfoot", "tr", "td", "th"}
	coloredElements := []string{"table", "thead", "tbody", "tfoot", "tr", "td", "th", "div", "p", "hr"}
	p := bluemonday.UGCPolicy().
		AllowStyles(emailCSSProperties...).Globally().
		AllowElements("center", "address", "main", "header", "footer", "nav", "font").
		AllowAttrs("bgcolor").Matching(emailColorRe).OnElements(coloredElements...).
		AllowAttrs("border", "cellpadding", "cellspacing").Matching(bluemonday.Integer).OnElements(tableElements...).
		AllowAttrs("background").Matching(emailImageURLRe).OnElements(tableElements...).
		AllowAttrs("align").Matching(bluemonday.CellAlign).
		OnElements("table", "caption", "p", "div", "hr", "h1", "h2", "h3", "h4", "h5", "h6").
		AllowAttrs("width").Matching(bluemonday.NumberOrPercent).OnElements("hr").
		AllowAttrs("face").Matching(emailFontFaceRe).OnElements("font").
		AllowAttrs("color").Matching(emailColorRe).OnElements("font").
		AllowAttrs("size").Matching(bluemonday.Integer).OnElements("font").
		AllowAttrs("start").Matching(bluemonday.Integer).OnElements("ol").
		AddTargetBlankToFullyQualifiedLinks(true).
		RequireNoReferrerOnFullyQualifiedLinks(true).
		SkipElementsContent("svg", "math", "template", "form")
	p.AllowDataURIImages()
	// Class attributes carry the message's own selectors; space-separated
	// tokens cannot carry markup.
	p.AllowAttrs("class").Matching(bluemonday.SpaceSeparatedTokens).Globally()
	return p
}
