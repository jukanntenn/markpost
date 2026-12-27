package post

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A message is written for a white page, and the page follows the viewer's
// theme. Its colours are carried into the dark theme the way mail clients
// carry them: a light surface turns dark, dark type turns light, and what is
// neither — an accent, an image — stays. A carried colour is written as
// light-dark(written, carried), so the light theme shows what was written.
//
// The carry reads colours in the forms below, from style sheets, style
// attributes, bgcolor and font color. A message it cannot read in full is
// shown as written, on paper that stays light; so is one that declares itself
// for light. One that handles the theme itself, by prefers-color-scheme, is
// left to it.

// namedColorTable is the CSS colour names, each as Chromium reports it.
const namedColorTable = `aliceblue=f0f8ff antiquewhite=faebd7 aqua=00ffff aquamarine=7fffd4 azure=f0ffff beige=f5f5dc ` +
	`bisque=ffe4c4 black=000000 blanchedalmond=ffebcd blue=0000ff blueviolet=8a2be2 brown=a52a2a ` +
	`burlywood=deb887 cadetblue=5f9ea0 chartreuse=7fff00 chocolate=d2691e coral=ff7f50 ` +
	`cornflowerblue=6495ed cornsilk=fff8dc crimson=dc143c cyan=00ffff darkblue=00008b darkcyan=008b8b ` +
	`darkgoldenrod=b8860b darkgray=a9a9a9 darkgreen=006400 darkgrey=a9a9a9 darkkhaki=bdb76b ` +
	`darkmagenta=8b008b darkolivegreen=556b2f darkorange=ff8c00 darkorchid=9932cc darkred=8b0000 ` +
	`darksalmon=e9967a darkseagreen=8fbc8f darkslateblue=483d8b darkslategray=2f4f4f ` +
	`darkslategrey=2f4f4f darkturquoise=00ced1 darkviolet=9400d3 deeppink=ff1493 deepskyblue=00bfff ` +
	`dimgray=696969 dimgrey=696969 dodgerblue=1e90ff firebrick=b22222 floralwhite=fffaf0 ` +
	`forestgreen=228b22 fuchsia=ff00ff gainsboro=dcdcdc ghostwhite=f8f8ff gold=ffd700 ` +
	`goldenrod=daa520 gray=808080 green=008000 greenyellow=adff2f grey=808080 honeydew=f0fff0 ` +
	`hotpink=ff69b4 indianred=cd5c5c indigo=4b0082 ivory=fffff0 khaki=f0e68c lavender=e6e6fa ` +
	`lavenderblush=fff0f5 lawngreen=7cfc00 lemonchiffon=fffacd lightblue=add8e6 lightcoral=f08080 ` +
	`lightcyan=e0ffff lightgoldenrodyellow=fafad2 lightgray=d3d3d3 lightgreen=90ee90 lightgrey=d3d3d3 ` +
	`lightpink=ffb6c1 lightsalmon=ffa07a lightseagreen=20b2aa lightskyblue=87cefa ` +
	`lightslategray=778899 lightslategrey=778899 lightsteelblue=b0c4de lightyellow=ffffe0 lime=00ff00 ` +
	`limegreen=32cd32 linen=faf0e6 magenta=ff00ff maroon=800000 mediumaquamarine=66cdaa ` +
	`mediumblue=0000cd mediumorchid=ba55d3 mediumpurple=9370db mediumseagreen=3cb371 ` +
	`mediumslateblue=7b68ee mediumspringgreen=00fa9a mediumturquoise=48d1cc mediumvioletred=c71585 ` +
	`midnightblue=191970 mintcream=f5fffa mistyrose=ffe4e1 moccasin=ffe4b5 navajowhite=ffdead ` +
	`navy=000080 oldlace=fdf5e6 olive=808000 olivedrab=6b8e23 orange=ffa500 orangered=ff4500 ` +
	`orchid=da70d6 palegoldenrod=eee8aa palegreen=98fb98 paleturquoise=afeeee palevioletred=db7093 ` +
	`papayawhip=ffefd5 peachpuff=ffdab9 peru=cd853f pink=ffc0cb plum=dda0dd powderblue=b0e0e6 ` +
	`purple=800080 rebeccapurple=663399 red=ff0000 rosybrown=bc8f8f royalblue=4169e1 ` +
	`saddlebrown=8b4513 salmon=fa8072 sandybrown=f4a460 seagreen=2e8b57 seashell=fff5ee sienna=a0522d ` +
	`silver=c0c0c0 skyblue=87ceeb slateblue=6a5acd slategray=708090 slategrey=708090 snow=fffafa ` +
	`springgreen=00ff7f steelblue=4682b4 tan=d2b48c teal=008080 thistle=d8bfd8 tomato=ff6347 ` +
	`turquoise=40e0d0 violet=ee82ee wheat=f5deb3 white=ffffff whitesmoke=f5f5f5 yellow=ffff00 ` +
	`yellowgreen=9acd32 `

type rgba struct {
	r, g, b uint8
	a       float32
}

var namedColors = sync.OnceValue(func() map[string]rgba {
	colors := make(map[string]rgba)
	for entry := range strings.FieldsSeq(namedColorTable) {
		name, digits, _ := strings.Cut(entry, "=")
		colors[name], _ = parseHex(digits)
	}
	return colors
})

// String writes the colour as a style sheet does.
func (c rgba) String() string {
	if c.a >= 1 {
		return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b)
	}
	return fmt.Sprintf("rgba(%d, %d, %d, %s)", c.r, c.g, c.b, strconv.FormatFloat(float64(c.a), 'g', 3, 64))
}

// luminance is the colour's relative luminance, its alpha aside.
func (c rgba) luminance() float64 {
	linear := func(channel uint8) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.r) + 0.7152*linear(c.g) + 0.0722*linear(c.b)
}

// over returns the colour as it lands on a backdrop.
func (c rgba) over(backdrop rgba) rgba {
	if c.a >= 1 {
		return c
	}
	mix := func(fore, back uint8) uint8 {
		return uint8(math.Round(float64(back) + float64(c.a)*(float64(fore)-float64(back))))
	}
	return rgba{mix(c.r, backdrop.r), mix(c.g, backdrop.g), mix(c.b, backdrop.b), 1}
}

func contrast(a, b rgba) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// parseColor reads a colour: a name, transparent, a hex triplet, quad,
// sextet or octet with '#', and rgb(), rgba(), hsl() and hsla() in either
// syntax. Anything else is not read.
func parseColor(value string) (rgba, bool) {
	s := strings.ToLower(strings.TrimSpace(value))
	if s == "transparent" {
		return rgba{}, true
	}
	if c, ok := namedColors()[s]; ok {
		return c, true
	}
	if strings.HasPrefix(s, "#") {
		return parseHex(s[1:])
	}
	for _, fn := range [...]string{"rgb", "rgba", "hsl", "hsla"} {
		if strings.HasPrefix(s, fn+"(") && strings.HasSuffix(s, ")") {
			return parseFunctionalColor(fn, s[len(fn)+1:len(s)-1])
		}
	}
	return rgba{}, false
}

// parseHex reads 3, 4, 6 or 8 hex digits as a colour.
func parseHex(digits string) (rgba, bool) {
	switch len(digits) {
	case 3, 4:
		var wide strings.Builder
		for i := 0; i < len(digits); i++ {
			wide.WriteByte(digits[i])
			wide.WriteByte(digits[i])
		}
		digits = wide.String()
	case 6, 8:
	default:
		return rgba{}, false
	}
	var channels [4]uint8
	for i := range len(digits) / 2 {
		v, err := strconv.ParseUint(digits[2*i:2*i+2], 16, 8)
		if err != nil {
			return rgba{}, false
		}
		channels[i] = uint8(v)
	}
	c := rgba{channels[0], channels[1], channels[2], 1}
	if len(digits) == 8 {
		c.a = float32(channels[3]) / 255
	}
	return c, true
}

// parseFunctionalColor reads rgb(), rgba(), hsl() and hsla() in both of their
// syntaxes: channels between commas, or between spaces with the alpha behind
// a slash.
func parseFunctionalColor(fn, inner string) (rgba, bool) {
	var parts []string
	if strings.Contains(inner, ",") {
		for part := range strings.SplitSeq(inner, ",") {
			if part = strings.TrimSpace(part); part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) < 3 || len(parts) > 4 {
			return rgba{}, false
		}
	} else {
		parts = strings.Fields(strings.ReplaceAll(inner, "/", " / "))
		switch {
		case len(parts) == 5 && parts[3] == "/":
			parts = append(parts[:3], parts[4])
		case len(parts) != 3:
			return rgba{}, false
		}
	}
	var c rgba
	if fn[0] == 'r' {
		channels := [3]*uint8{&c.r, &c.g, &c.b}
		for i, channel := range channels {
			v, reads := cssNumber(parts[i], 255)
			if !reads {
				return rgba{}, false
			}
			*channel = uint8(math.Round(v))
		}
	} else {
		h, reads := cssAngle(parts[0])
		s, readsS := cssNumber(parts[1], 100)
		l, readsL := cssNumber(parts[2], 100)
		if !reads || !readsS || !readsL {
			return rgba{}, false
		}
		c = hslColor(math.Mod(h, 360)/360, s/100, l/100)
	}
	c.a = 1
	if len(parts) == 4 {
		a, reads := cssNumber(parts[3], 1)
		if !reads {
			return rgba{}, false
		}
		c.a = float32(a)
	}
	return c, true
}

// cssNumber reads a channel: a number, or a percentage of full, never below
// zero or above full.
func cssNumber(token string, full float64) (float64, bool) {
	percent := strings.HasSuffix(token, "%")
	v, err := strconv.ParseFloat(strings.TrimSuffix(token, "%"), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if percent {
		v = v * full / 100
	}
	return min(max(v, 0), full), true
}

// cssAngle reads an angle in any of its units, in degrees.
func cssAngle(token string) (float64, bool) {
	for unit, degrees := range map[string]float64{"grad": 0.9, "rad": 180 / math.Pi, "turn": 360, "deg": 1} {
		if strings.HasSuffix(token, unit) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(token, unit), 64)
			return v * degrees, err == nil
		}
	}
	v, err := strconv.ParseFloat(token, 64)
	return v, err == nil
}

// hslColor writes hue (in turns), saturation and lightness as a colour.
func hslColor(h, s, l float64) rgba {
	var r, g, b float64
	if s == 0 {
		r, g, b = l, l, l
	} else {
		q := l + s - l*s
		if l < 0.5 {
			q = l * (1 + s)
		}
		p := 2*l - q
		r, g, b = hueToRGB(p, q, h+1.0/3), hueToRGB(p, q, h), hueToRGB(p, q, h-1.0/3)
	}
	return rgba{uint8(math.Round(r * 255)), uint8(math.Round(g * 255)), uint8(math.Round(b * 255)), 1}
}

func hueToRGB(p, q, t float64) float64 {
	switch {
	case t < 0:
		t++
	case t > 1:
		t--
	}
	switch {
	case t < 1.0/6:
		return p + (q-p)*6*t
	case t < 0.5:
		return q
	case t < 2.0/3:
		return p + (q-p)*(2.0/3-t)*6
	}
	return p
}

func toHSL(c rgba) (h, s, l float64) {
	r, g, b := float64(c.r)/255, float64(c.g)/255, float64(c.b)/255
	hi, lo := max(r, g, b), min(r, g, b)
	l = (hi + lo) / 2
	if hi == lo {
		return 0, 0, l
	}
	d := hi - lo
	if l > 0.5 {
		s = d / (2 - hi - lo)
	} else {
		s = d / (hi + lo)
	}
	switch hi {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h / 6, s, l
}

// The page as a message is written for, and as the dark theme paints it.
var (
	lightPage = rgba{0xff, 0xff, 0xff, 1}
	darkPage  = rgba{0x1b, 0x19, 0x17, 1}
)

type carryKind uint8

const (
	carryType carryKind = iota
	carrySurface
	carryLine
)

// carry returns the colour the dark theme shows, and whether it differs from
// what was written: type that would not read on the dark page is lifted, a
// light surface is turned dark, a light line is dimmed. A translucent colour
// is judged where it lands, which is not where it landed in the light.
func (k carryKind) carry(c rgba) (rgba, bool) {
	switch k {
	case carryType:
		if c.a == 0 || contrast(c.over(darkPage), darkPage) >= 4.5 {
			return rgba{}, false
		}
		h, s, l := toHSL(c.over(lightPage))
		if l < 0.3 {
			l = 0.92
		} else {
			l = 0.78
		}
		return hslColor(h, s, l), true
	case carrySurface:
		if c.luminance() <= 0.4 {
			return rgba{}, false
		}
		h, s, l := toHSL(c)
		if s > 0.08 {
			s *= 0.35
		}
		return hslColor(h, s, 0.15+0.09*min(max(l-0.70, 0), 0.30)/0.30), true
	default:
		if c.luminance() <= 0.4 {
			return rgba{}, false
		}
		h, s, _ := toHSL(c)
		return hslColor(h, s*0.3, 0.32), true
	}
}

// carryProp is a property whose colour is carried: how, and whether its
// value is the colour alone or a shorthand the colour sits in.
type carryProp struct {
	kind  carryKind
	whole bool
}

var carryProps = func() map[string]carryProp {
	props := map[string]carryProp{
		"color":                 {carryType, true},
		"background-color":      {carrySurface, true},
		"background":            {carrySurface, false},
		"outline-color":         {carryLine, true},
		"column-rule-color":     {carryLine, true},
		"text-decoration-color": {carryLine, true},
		"outline":               {carryLine, false},
		"column-rule":           {carryLine, false},
	}
	for _, side := range [...]string{"", "-top", "-right", "-bottom", "-left", "-block", "-inline"} {
		props["border"+side] = carryProp{carryLine, false}
		props["border"+side+"-color"] = carryProp{carryLine, true}
	}
	return props
}()

// cssColorKeywords are values of a colour property that name no colour of
// their own.
var cssColorKeywords = map[string]bool{
	"currentcolor": true, "inherit": true, "initial": true, "unset": true, "revert": true, "revert-layer": true,
}

var importantTail = regexp.MustCompile(`(?i)\s*!\s*important\s*$`)

// carryDeclaration carries one declaration, and reports false for one the
// carry cannot read. One that changes is written twice: as it was, then as
// light-dark(), which a style sheet without it ignores.
func carryDeclaration(decl string) (string, bool) {
	property, value, found := strings.Cut(decl, ":")
	if !found {
		return decl, true
	}
	property, value = strings.ToLower(strings.TrimSpace(property)), strings.TrimSpace(value)
	if property == "" || property[0] == '@' {
		return decl, true
	}
	important := ""
	if tail := importantTail.FindString(value); tail != "" {
		important = " !important"
		value = strings.TrimSpace(strings.TrimSuffix(value, tail))
	}
	if strings.HasPrefix(property, "--") {
		// A variable is set here and used elsewhere: where, and as type, a
		// surface or a line, only its use would say.
		return decl, !holdsColor(value)
	}
	if property == "background-image" {
		return decl, strings.EqualFold(value, "none")
	}
	prop, ok := carryProps[property]
	if !ok {
		return decl, true
	}
	if prop.whole {
		if cssColorKeywords[strings.ToLower(value)] {
			return decl, true
		}
		c, reads := parseColor(value)
		if !reads {
			return decl, false
		}
		return carryColor(decl, property, value, c, important, prop.kind)
	}
	return carryShorthand(decl, property, value, important, prop.kind)
}

func carryColor(decl, property, written string, c rgba, important string, kind carryKind) (string, bool) {
	carried, changed := kind.carry(c)
	if !changed {
		return decl, true
	}
	return decl + "; " + property + ":light-dark(" + written + ", " + carried.String() + ")" + important, true
}

// carryShorthand carries the one colour of a shorthand such as
// `1px solid #ddd`: a value with two is not read.
func carryShorthand(decl, property, value, important string, kind carryKind) (string, bool) {
	tokens := splitTokens(value)
	found := -1
	var c rgba
	for i, token := range tokens {
		if cssColorKeywords[strings.ToLower(token)] {
			continue
		}
		parsed, reads := parseColor(token)
		if !reads {
			continue
		}
		if found >= 0 {
			return decl, false
		}
		found, c = i, parsed
	}
	if found < 0 {
		return decl, true
	}
	carried, changed := kind.carry(c)
	if !changed {
		return decl, true
	}
	tokens[found] = "light-dark(" + tokens[found] + ", " + carried.String() + ")"
	return decl + "; " + property + ":" + strings.Join(tokens, " ") + important, true
}

// splitTokens splits a value where whitespace sits outside parentheses.
func splitTokens(value string) []string {
	var tokens []string
	depth, start := 0, -1
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && isCSSSpace(c):
			if start >= 0 {
				tokens = append(tokens, value[start:i])
				start = -1
			}
		default:
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		tokens = append(tokens, value[start:])
	}
	return tokens
}

func holdsColor(value string) bool {
	for _, token := range splitTokens(value) {
		if _, reads := parseColor(token); reads && token != "transparent" {
			return true
		}
	}
	return false
}

// carryDeclarationList carries the declarations of a style attribute, and
// returns it as it was when none of them changes.
func carryDeclarationList(style string) (string, bool) {
	var decls []string
	changed := false
	for start := 0; start < len(style); {
		end, reads := declarationEnd(style, start)
		if !reads {
			return style, false
		}
		decl, carries := carryDeclaration(strings.TrimSpace(style[start:end]))
		if !carries {
			return style, false
		}
		changed = changed || decl != strings.TrimSpace(style[start:end])
		if decl != "" {
			decls = append(decls, decl)
		}
		start = end + 1
	}
	if !changed {
		return style, true
	}
	return strings.Join(decls, "; "), true
}

// declarationEnd returns where the declaration starting at start ends: its
// semicolon, or the end of the style. It reports false for a string or a
// comment left open.
func declarationEnd(style string, start int) (int, bool) {
	depth := 0
	var quote byte
	for i := start; i < len(style); i++ {
		switch c := style[i]; {
		case quote != 0:
			switch c {
			case '\\':
				i++
			case quote:
				quote = 0
			}
		case c == '/' && strings.HasPrefix(style[i:], "/*"):
			end := strings.Index(style[i+2:], "*/")
			if end < 0 {
				return 0, false
			}
			i += end + 3
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == ';' && depth == 0:
			return i, true
		}
	}
	return len(style), quote == 0
}

// carryStylesheet carries every declaration of a style sheet, the rules
// inside at-rules and keyframes included. It reports false for a sheet with
// anything the carry cannot read — a colour it may hide behind — or that is
// not rules and declarations all the way down: a string or comment left
// open, a brace left unmatched. What it cannot tell apart, it does not touch.
func carryStylesheet(css string) (string, bool) {
	if !carriesColors(css) {
		return css, false
	}
	var out strings.Builder
	i := 0
	if !carryGroup(css, &i, &out, false) {
		return css, false
	}
	return out.String(), true
}

// carryGroup carries what follows to the end of the block it is in, past its
// closing brace, or to the end of the sheet: rules, and in a block the
// declarations before them. A rule that follows a declaration is not read.
func carryGroup(css string, i *int, out *strings.Builder, inBlock bool) bool {
	declared := false
	for {
		if !copySpace(css, i, out) {
			return false
		}
		if *i >= len(css) {
			return !inBlock
		}
		start := *i
		if !skipWord(css, i) {
			return false
		}
		word := css[start:*i]
		stop := byte(0)
		if *i < len(css) {
			stop = css[*i]
		}
		if stop == '{' {
			if declared {
				return false
			}
			out.WriteString(word)
			out.WriteByte('{')
			*i++
			if !carryGroup(css, i, out, true) {
				return false
			}
			out.WriteByte('}')
			continue
		}
		if stop == '}' && !inBlock {
			return false
		}
		text, ok := word, true
		if inBlock && !strings.HasPrefix(word, "@") {
			text, ok = carryDeclaration(word)
			declared = true
		}
		if !ok {
			return false
		}
		out.WriteString(text)
		switch stop {
		case ';':
			out.WriteByte(';')
			*i++
		case '}':
			*i++
			return true
		default:
			return !inBlock
		}
	}
}

func isCSSSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// copySpace copies the whitespace and comments at i to out, and reports
// false for a comment that never closes.
func copySpace(css string, i *int, out *strings.Builder) bool {
	for *i < len(css) {
		switch {
		case strings.HasPrefix(css[*i:], "/*"):
			end := strings.Index(css[*i+2:], "*/")
			if end < 0 {
				return false
			}
			end += *i + 4
			out.WriteString(css[*i:end])
			*i = end
		case isCSSSpace(css[*i]):
			out.WriteByte(css[*i])
			*i++
		default:
			return true
		}
	}
	return true
}

// skipWord advances i over a word — a rule's prelude or a declaration — to
// the byte that ends it: ';', '{' or '}' outside strings, comments and
// parentheses. It reports false for a string or a comment that never closes.
func skipWord(css string, i *int) bool {
	depth := 0
	var quote byte
	for *i < len(css) {
		c := css[*i]
		switch {
		case quote != 0:
			switch c {
			case '\\':
				*i++
			case quote:
				quote = 0
			}
		case strings.HasPrefix(css[*i:], "/*"):
			end := strings.Index(css[*i+2:], "*/")
			if end < 0 {
				return false
			}
			*i += end + 4
			continue
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && (c == ';' || c == '{' || c == '}'):
			return true
		}
		*i++
	}
	return quote == 0
}

// carryBlind is where a colour could sit that the carry cannot read.
var carryBlind = [...]string{
	"url(", "gradient(", "var(", "color-mix(", "light-dark(", "color(", "oklch(", "oklab(",
	"lab(", "lch(", "hwb(", "image-set(", "image(", "element(", "paint(", "cross-fade(",
	"attr(", "counter(", "expression(", "progid:",
}

// carriesColors reports whether nothing the carry cannot read is in text.
func carriesColors(text string) bool {
	lower := strings.ToLower(text)
	for _, spot := range carryBlind {
		if strings.Contains(lower, spot) {
			return false
		}
	}
	return true
}

// carryTree carries the colours the elements under body set: in style
// attributes, and as bgcolor and font color, which become style
// declarations, the one place light-dark() can be written. Nothing is
// changed unless all of it can be.
func carryTree(body *xhtml.Node) bool {
	var changes []func()
	ok := true
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		if n.Type != xhtml.ElementNode || !ok {
			return
		}
		for _, attr := range n.Attr {
			switch attr.Key {
			case "style":
				style, carries := carryDeclarationList(attr.Val)
				if !carries || !carriesColors(attr.Val) {
					ok = false
					return
				}
				if style != attr.Val {
					changes = append(changes, func() { setAttr(n, "style", style) })
				}
			case "bgcolor":
				add, carries := carryAttribute("background-color", attr.Val, carrySurface)
				if !carries {
					ok = false
					return
				}
				if add != "" {
					changes = append(changes, func() { appendStyle(n, add) })
				}
			case "color":
				if n.Data != "font" {
					continue
				}
				add, carries := carryAttribute("color", attr.Val, carryType)
				if !carries {
					ok = false
					return
				}
				if add != "" {
					changes = append(changes, func() { appendStyle(n, add) })
				}
			case "background":
				// A table's background image: a picture the carry cannot read.
				if strings.TrimSpace(attr.Val) != "" {
					ok = false
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	for c := body.FirstChild; c != nil; c = c.NextSibling {
		visit(c)
	}
	if !ok {
		return false
	}
	for _, change := range changes {
		change()
	}
	return true
}

// carryAttribute carries a presentational colour attribute and returns the
// style declaration that writes it in both themes.
func carryAttribute(property, value string, kind carryKind) (string, bool) {
	c, reads := parseColor(value)
	if !reads {
		return "", false
	}
	carried, changed := kind.carry(c)
	if !changed {
		return "", true
	}
	return property + ":" + value + ";" + property + ":light-dark(" + value + ", " + carried.String() + ")", true
}

func setAttr(n *xhtml.Node, key, value string) {
	for i, attr := range n.Attr {
		if attr.Key == key {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, xhtml.Attribute{Key: key, Val: value})
}

func appendStyle(n *xhtml.Node, decl string) {
	style := ""
	for _, attr := range n.Attr {
		if attr.Key == "style" {
			style = strings.TrimSpace(attr.Val)
		}
	}
	if style != "" {
		style += "; "
	}
	setAttr(n, "style", style+decl)
}

// dropLightPage takes the rule for a message's <body> and leaves out a light
// page background: the page is markpost's, and carried, that background
// would turn the frame into a lighter box inside the dark page. A dark one
// stays, as a message may be written on it. What is left of the rule is
// returned, possibly nothing.
func dropLightPage(rule string) string {
	open := strings.Index(rule, "{")
	if open < 0 {
		return rule
	}
	var kept []string
	for start := open + 1; start < len(rule); {
		end, reads := declarationEnd(rule, start)
		if !reads {
			return rule
		}
		decl := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rule[start:end]), "}"))
		start = end + 1
		property, value, _ := strings.Cut(decl, ":")
		property, value = strings.ToLower(strings.TrimSpace(property)), strings.TrimSpace(value)
		if property == "background" || property == "background-color" {
			if c, reads := parseColor(value); reads {
				if _, light := carrySurface.carry(c); light {
					continue
				}
			}
		}
		if decl != "" {
			kept = append(kept, decl)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return rule[:open+1] + strings.Join(kept, ";") + "}\n"
}

// carryBody carries what the sanitizer left of a message's markup: the
// colours its elements set in style attributes, bgcolor and font color. It
// reports false, and changes nothing, for markup the carry cannot read in
// full.
func carryBody(markup string) (string, bool) {
	nodes, err := xhtml.ParseFragment(strings.NewReader(markup),
		&xhtml.Node{Type: xhtml.ElementNode, DataAtom: atom.Body, Data: "body"})
	if err != nil {
		return markup, false
	}
	// The nodes are parsed in a body, as markup in a page is, and hung under
	// one to walk.
	root := &xhtml.Node{Type: xhtml.ElementNode, DataAtom: atom.Body, Data: "body"}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	if !carryTree(root) {
		return markup, false
	}
	var out bytes.Buffer
	for n := root.FirstChild; n != nil; n = n.NextSibling {
		if err := xhtml.Render(&out, n); err != nil {
			return markup, false
		}
	}
	return out.String(), true
}

var colorSchemeDecl = regexp.MustCompile(`(?i)(?:^|[;{])\s*color-scheme\s*:\s*([^;}]+)`)

// messageColorScheme reports the themes a message says it is written for, by
// its meta elements or its style sheet. A scheme naming dark is the
// message's own to handle; one naming light alone keeps it on light paper.
func messageColorScheme(doc *xhtml.Node, css string) (light, dark bool) {
	note := func(schemes string) {
		schemes = strings.ToLower(schemes)
		dark = dark || strings.Contains(schemes, "dark")
		light = light || strings.Contains(schemes, "light")
	}
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode && n.Data == "meta" {
			name, content := "", ""
			for _, attr := range n.Attr {
				switch attr.Key {
				case "name":
					name = strings.ToLower(attr.Val)
				case "content":
					content = attr.Val
				}
			}
			if name == "color-scheme" || name == "supported-color-schemes" {
				note(content)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	for _, decl := range colorSchemeDecl.FindAllStringSubmatch(css, -1) {
		note(decl[1])
	}
	return light, dark
}
