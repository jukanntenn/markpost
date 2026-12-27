package post

import (
	"bytes"
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

func TestParseColor(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		want  rgba
		reads bool
	}{
		"a name":                       {"White", rgba{255, 255, 255, 1}, true},
		"transparent":                  {"transparent", rgba{0, 0, 0, 0}, true},
		"a hex triplet":                {"#f00", rgba{255, 0, 0, 1}, true},
		"a hex quad":                   {"#f00c", rgba{255, 0, 0, 204.0 / 255}, true},
		"a hex sextet":                 {"#C2410C", rgba{194, 65, 12, 1}, true},
		"a hex octet":                  {"#11223380", rgba{17, 34, 51, 128.0 / 255}, true},
		"rgb with commas":              {"rgb(1, 2, 3)", rgba{1, 2, 3, 1}, true},
		"rgb with a trailing comma":    {"rgb(1, 2, 3,)", rgba{1, 2, 3, 1}, true},
		"rgba":                         {"rgba(1, 2, 3, 0.5)", rgba{1, 2, 3, 0.5}, true},
		"rgb percentages":              {"rgb(0%, 50%, 100%)", rgba{0, 128, 255, 1}, true},
		"rgb with a slash":             {"rgb(0 0 0 / 50%)", rgba{0, 0, 0, 0.5}, true},
		"rgb clamps":                   {"rgb(300, -5, 12.6)", rgba{255, 0, 13, 1}, true},
		"hsl":                          {"hsl(120, 100%, 50%)", rgba{0, 255, 0, 1}, true},
		"hsl in spaces":                {"hsl(30 100% 50%)", rgba{255, 128, 0, 1}, true},
		"hsla in turns":                {"hsla(0.5turn, 100%, 50%, .25)", rgba{0, 255, 255, 0.25}, true},
		"hsl in radians":               {"hsl(3.14159265rad, 100%, 50%)", rgba{0, 255, 255, 1}, true},
		"a hue past a turn":            {"hsl(480deg, 100%, 50%)", rgba{0, 255, 0, 1}, true},
		"a hex of the wrong length":    {"#ff", rgba{}, false},
		"a hex off its digits":         {"#fgg", rgba{}, false},
		"too few channels":             {"rgb(1, 2)", rgba{}, false},
		"a NaN":                        {"rgb(NaN, 0, 0)", rgba{}, false},
		"a current colour":             {"currentcolor", rgba{}, false},
		"a variable":                   {"var(--x)", rgba{}, false},
		"another function":             {"color-mix(in srgb, red, blue)", rgba{}, false},
		"something after the function": {"rgb(0, 0, 0) 12px", rgba{}, false},
		"no colour":                    {"12px", rgba{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, reads := parseColor(tc.value)
			if reads != tc.reads || got != tc.want {
				t.Errorf("parseColor(%q) = %v, %v; want %v, %v", tc.value, got, reads, tc.want, tc.reads)
			}
		})
	}
}

func TestCarryKindCarry(t *testing.T) {
	for name, tc := range map[string]struct {
		kind    carryKind
		written string
		want    string
		changes bool
	}{
		// Type written for a white page is lifted; its hue stays.
		"dark type":                     {carryType, "#333333", "#ebebeb", true},
		"the page's own text":           {carryType, "#1c1917", "#edeae9", true},
		"terracotta type":               {carryType, "#9a3412", "#f3b19b", true},
		"stone type":                    {carryType, "#78716c", "#cac6c4", true},
		"red, a shade short of reading": {carryType, "red", "#ff8f8f", true},
		"translucent dark type":         {carryType, "rgba(0,0,0,0.54)", "#c7c7c7", true},
		"white type stays":              {carryType, "#ffffff", "", false},
		"a green that reads on dark":    {carryType, "#16a34a", "", false},
		"hidden type stays hidden":      {carryType, "transparent", "", false},
		// A light surface turns dark: white sits a little above the page.
		"white surface":            {carrySurface, "#ffffff", "#3d3d3d", true},
		"off-white surface":        {carrySurface, "#f5f5f5", "#3a3a3a", true},
		"a pale tint":              {carrySurface, "#fdd", "#4c2424", true},
		"gold, light by its green": {carrySurface, "#ffd700", "#342f19", true},
		"an accent surface stays":  {carrySurface, "#c2410c", "", false},
		"a dark surface stays":     {carrySurface, "#1c1917", "", false},
		// A light line is dimmed to where it shows on dark.
		"a stone line":         {carryLine, "#d6d3d1", "#535150", true},
		"a white line":         {carryLine, "#ffffff", "#525252", true},
		"an accent line stays": {carryLine, "#c2410c", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			c, ok := parseColor(tc.written)
			if !ok {
				t.Fatalf("parseColor(%q) does not read", tc.written)
			}
			carried, changed := tc.kind.carry(c)
			if changed != tc.changes || (changed && carried.String() != tc.want) {
				t.Errorf("carry(%q) = %s, %v; want %s, %v", tc.written, carried, changed, tc.want, tc.changes)
			}
		})
	}
}

func TestCarryDeclaration(t *testing.T) {
	for name, tc := range map[string]struct{ decl, want string }{
		// A declaration that changes is written twice: as it was, then as the theme's pair.
		"dark type":                     {"color:#333", "color:#333; color:light-dark(#333, #ebebeb)"},
		"important":                     {"color: #333 !important", "color: #333 !important; color:light-dark(#333, #ebebeb) !important"},
		"a surface":                     {"background:#fff", "background:#fff; background:light-dark(#fff, #3d3d3d)"},
		"a background colour":           {"background-color: #f5f5f5", "background-color: #f5f5f5; background-color:light-dark(#f5f5f5, #3a3a3a)"},
		"a border":                      {"border:1px solid #ddd", "border:1px solid #ddd; border:1px solid light-dark(#ddd, #525252)"},
		"a border with spaces":          {"border-top: 1px solid #eee", "border-top: 1px solid #eee; border-top:1px solid light-dark(#eee, #525252)"},
		"white type stays":              {"color:white", "color:white"},
		"a green that reads on dark":    {"color:#16a34a", "color:#16a34a"},
		"a keyword":                     {"color:inherit", "color:inherit"},
		"the current colour":            {"border:1px solid currentcolor", "border:1px solid currentcolor"},
		"a border without a colour":     {"border-bottom:1px solid", "border-bottom:1px solid"},
		"a translucent dark line stays": {"border-top: 1px solid rgb(0 0 0 / 5%)", "border-top: 1px solid rgb(0 0 0 / 5%)"},
		"an accent line stays":          {"border-left:3px solid #c2410c", "border-left:3px solid #c2410c"},
		"no background image":           {"background-image:none", "background-image:none"},
		"a variable without a colour":   {"--gap: 8px", "--gap: 8px"},
		"another property":              {"padding: 16px", "padding: 16px"},
		"not a declaration":             {"8px", "8px"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, _ := carryDeclaration(tc.decl); got != tc.want {
				t.Errorf("carryDeclaration(%q) = %q, want %q", tc.decl, got, tc.want)
			}
		})
	}

	for name, decl := range map[string]string{
		"a variable the carry cannot follow": "color:var(--text)",
		"a colour function":                  "color:oklch(50% 0.1 30)",
		"a variable holding a colour":        "--brand:#c2410c",
		"a background image":                 "background-image:linear-gradient(#fff,#000)",
		"two colours in a shorthand":         "border:1px solid red blue",
		"a colour it cannot read":            "color:some-invention",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			got, ok := carryDeclaration(decl)
			if ok {
				t.Errorf("carryDeclaration(%q) = %q, true; want false", decl, got)
			}
		})
	}
}

func TestCarryDeclarationList(t *testing.T) {
	style := "color:#333;background:#fff;padding:0"
	want := "color:#333; color:light-dark(#333, #ebebeb); background:#fff; background:light-dark(#fff, #3d3d3d); padding:0"
	if got, ok := carryDeclarationList(style); !ok || got != want {
		t.Errorf("carryDeclarationList(%q) = %q, %v; want %q", style, got, ok, want)
	}
	if got, ok := carryDeclarationList("color:white;background:#c2410c"); !ok || got != "color:white;background:#c2410c" {
		t.Errorf("a list where nothing changes is returned as it was: %q, %v", got, ok)
	}
	if _, ok := carryDeclarationList("color:var(--x)"); ok {
		t.Error("a list the carry cannot read is refused")
	}
}

func TestCarryStylesheet(t *testing.T) {
	for name, tc := range map[string]struct{ css, want string }{
		"a rule at the top":                          {"body{font-family:Arial}.btn{display:inline-block;padding:12px}", "body{font-family:Arial}.btn{display:inline-block;padding:12px}"},
		"inside a media query":                       {"@media (max-width:600px){.btn{display:block;color:#000}}", "@media (max-width:600px){.btn{display:block;color:#000; color:light-dark(#000, #ebebeb)}}"},
		"a selector with a comma and a pseudo-class": {"a, a:visited{color:#00f;text-decoration:none}", "a, a:visited{color:#00f; color:light-dark(#00f, #8f8fff);text-decoration:none}"},
		"a comment":                                  {"/* color:#000 */p{color:#000}", "/* color:#000 */p{color:#000; color:light-dark(#000, #ebebeb)}"},
		"a string with a brace":                      {`p::before{content:"}";color:white}`, `p::before{content:"}";color:white}`},
		"a font face":                                {"@font-face{font-family:'X';font-display:swap}", "@font-face{font-family:'X';font-display:swap}"},
		"keyframes":                                  {"@keyframes a{0%{opacity:0}to{opacity:1}}", "@keyframes a{0%{opacity:0}to{opacity:1}}"},
		"an at-statement":                            {`@charset "utf-8";p{color:#000}`, `@charset "utf-8";p{color:#000; color:light-dark(#000, #ebebeb)}`},
		"whitespace kept":                            {"\np {\n  color: #000;\n}\n", "\np {\n  color: #000; color:light-dark(#000, #ebebeb);\n}\n"},
		"a declaration to the last brace":            {"p{color:#000}", "p{color:#000; color:light-dark(#000, #ebebeb)}"},
		"a selector that holds a brace in a string":  {`a[title="}"]{color:#000}`, `a[title="}"]{color:#000; color:light-dark(#000, #ebebeb)}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got, ok := carryStylesheet(tc.css); !ok || got != tc.want {
				t.Errorf("carryStylesheet(%q) = %q, %v; want %q", tc.css, got, ok, tc.want)
			}
		})
	}

	for name, css := range map[string]string{
		"a brace left open":          "p{color:#000",
		"a brace never opened":       "p{color:#000}}",
		"a comment left open":        "p{/* color:#000;color:#000}",
		"a string left open":         `p{content:"a;color:#000}`,
		"a colour it cannot read":    "p{color:var(--x)}",
		"a rule after a declaration": "p{color:#000;&:hover{color:red}}",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			if got, ok := carryStylesheet(css); ok {
				t.Errorf("carryStylesheet(%q) = %q, true; want false", css, got)
			}
		})
	}
}

// parseFragment parses an HTML fragment the way a message is parsed, and
// returns its body.
func parseFragment(t *testing.T, fragment string) *xhtml.Node {
	t.Helper()
	doc, err := xhtml.Parse(strings.NewReader(fragment))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return documentBody(doc)
}

// renderChildren renders what a body holds.
func renderChildren(t *testing.T, body *xhtml.Node) string {
	t.Helper()
	var out bytes.Buffer
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if err := xhtml.Render(&out, n); err != nil {
			t.Fatalf("render: %v", err)
		}
	}
	return out.String()
}

func TestCarryTree(t *testing.T) {
	t.Run("style attributes, bgcolor and font color are carried", func(t *testing.T) {
		body := parseFragment(t, `<div style="color:#333;background:#fff">a</div>`+
			`<table bgcolor="#f5f5f5"><tr><td style="padding:4px" bgcolor="#ffffff">b</td></tr></table>`+
			`<font color="#000000" size="2">c</font><hr style="border-top:1px solid #ddd">`)
		if !carryTree(body) {
			t.Fatal("carryTree = false, want true")
		}
		want := `<div style="color:#333; color:light-dark(#333, #ebebeb); background:#fff; background:light-dark(#fff, #3d3d3d)">a</div>` +
			`<table bgcolor="#f5f5f5" style="background-color:#f5f5f5;background-color:light-dark(#f5f5f5, #3a3a3a)"><tbody>` +
			`<tr><td style="padding:4px; background-color:#ffffff;background-color:light-dark(#ffffff, #3d3d3d)" bgcolor="#ffffff">b</td></tr></tbody></table>` +
			`<font color="#000000" size="2" style="color:#000000;color:light-dark(#000000, #ebebeb)">c</font>` +
			`<hr style="border-top:1px solid #ddd; border-top:1px solid light-dark(#ddd, #525252)"/>`
		if got := renderChildren(t, body); got != want {
			t.Errorf("carried =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("an accent is left as it is", func(t *testing.T) {
		fragment := `<a style="background:#c2410c;color:#fff">run</a>`
		body := parseFragment(t, fragment)
		if !carryTree(body) {
			t.Fatal("carryTree = false, want true")
		}
		if got := renderChildren(t, body); got != fragment {
			t.Errorf("carried = %q, want the fragment as it is", got)
		}
	})

	for name, fragment := range map[string]string{
		"a background image":      `<table background="https://img.example/bg.png"><tr><td>a</td></tr></table>`,
		"a style it cannot read":  `<p style="background-image:linear-gradient(#fff,#000)">a</p>`,
		"a variable in a style":   `<p style="color:var(--text)">a</p>`,
		"a colour it cannot read": `<table><tr><td bgcolor="oklch(50% 0.1 30)">a</td></tr></table>`,
	} {
		t.Run("refuses "+name+", changing nothing", func(t *testing.T) {
			body := parseFragment(t, `<p style="color:#000">first</p>`+fragment)
			before := renderChildren(t, body)
			if carryTree(body) {
				t.Fatal("carryTree = true, want false")
			}
			if got := renderChildren(t, body); got != before {
				t.Errorf("carried =\n%s\nwant the fragment untouched\n%s", got, before)
			}
		})
	}
}

func TestDropLightPage(t *testing.T) {
	for name, tc := range map[string]struct{ rule, want string }{
		"a light page":               {"body{background-color:#eef0f3}\n", ""},
		"a white page, and the rest": {"body{background: #fff;color: #000;padding: 0}\n", "body{color: #000;padding: 0}\n"},
		"a dark page stays":          {"body{background:#111;color:#fff}\n", "body{background:#111;color:#fff}\n"},
		"no background at all":       {"body{color:#000}\n", "body{color:#000}\n"},
		"not a rule":                 {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := dropLightPage(tc.rule); got != tc.want {
				t.Errorf("dropLightPage(%q) = %q, want %q", tc.rule, got, tc.want)
			}
		})
	}
}

func TestCarriesColors(t *testing.T) {
	for _, text := range []string{"a{background:url(x.png)}", "a{background:Linear-Gradient(#fff,#000)}", "a{color:var(--x)}", `<p style="background-image: url(x)">`} {
		if carriesColors(text) {
			t.Errorf("carriesColors(%q) = true, want false", text)
		}
	}
	for _, text := range []string{"a{color:#000}", `a[title="gradient"]{color:red}`, "a{color:currentColor}"} {
		if !carriesColors(text) {
			t.Errorf("carriesColors(%q) = false, want true", text)
		}
	}
}

func TestMessageColorScheme(t *testing.T) {
	for name, tc := range map[string]struct {
		head, css   string
		light, dark bool
	}{
		"nothing declared":                   {"", "p{color:red}", false, false},
		"a media query is not a declaration": {"", "@media (prefers-color-scheme:dark){p{color:red}}", false, false},
		"a light declaration":                {"", ":root{color-scheme:only light}", true, false},
		"a dark declaration":                 {"", "html{color-scheme:light dark}", true, true},
		"a light meta":                       {`<meta name="color-scheme" content="light">`, "", true, false},
		"a supported dark scheme":            {`<meta name="supported-color-schemes" content="light dark">`, "", true, true},
		"another meta":                       {`<meta name="viewport" content="width=device-width">`, "", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := xhtml.Parse(strings.NewReader("<html><head>" + tc.head + "</head><body></body></html>"))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			light, dark := messageColorScheme(doc, tc.css)
			if light != tc.light || dark != tc.dark {
				t.Errorf("messageColorScheme = light %v, dark %v; want %v, %v", light, dark, tc.light, tc.dark)
			}
		})
	}
}
