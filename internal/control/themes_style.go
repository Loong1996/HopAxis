package control

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Both the editor and theme.css compile to the same closed schema. No source
// CSS, selectors or arbitrary units reach public responses or the CSSOM.
var themeStyleBounds = map[string][2]int{
	"radius": {4, 32}, "gap": {10, 28}, "pad": {16, 32}, "rail": {200, 260},
}
var themeTemplates = map[string][]string{
	"console": {"normal", "wide"},
	"login":   {"center", "split"},
	"portal":  {"columns", "stack"},
	"pay":     {"columns", "stack"},
	"status":  {"columns", "stack"},
}

func (d *themeDesign) decorValid() bool {
	for key, value := range d.Styles {
		r, ok := themeStyleBounds[key]
		if !ok || value < r[0] || value > r[1] {
			return false
		}
	}
	for page, layout := range d.Template {
		if !slices.Contains(themeTemplates[page], layout) {
			return false
		}
	}
	if (d.Wallpaper == "" || d.Wallpaper == "login") && (d.Effects == "drift" || d.Effects == "both") {
		return false
	}
	return slices.Contains([]string{"", "login", "site", "orbit", "dawn"}, d.Wallpaper) &&
		slices.Contains([]string{"", "none", "ripple", "drift", "both"}, d.Effects)
}

var themeCSSBlock = regexp.MustCompile(`^\s*:root\s*\{([^{}]*)\}\s*$`)
var themeCSSProperty = regexp.MustCompile(`^\s*--ha-([a-z]+)\s*:\s*([1-9][0-9]{0,2})px\s*$`)

func themeStyles(raw []byte) (map[string]int, error) {
	invalid := problem(422, "theme.css 仅支持受限的像素变量，不能重复声明")
	rule := themeCSSBlock.FindSubmatch(raw)
	if rule == nil {
		return nil, invalid
	}
	values := map[string]int{}
	for _, declaration := range strings.Split(strings.TrimSuffix(strings.TrimSpace(string(rule[1])), ";"), ";") {
		m := themeCSSProperty.FindStringSubmatch(declaration)
		if m == nil || values[m[1]] != 0 {
			return nil, invalid
		}
		n, _ := strconv.Atoi(m[2])
		values[m[1]] = n
	}
	if !(&themeDesign{Styles: values}).decorValid() {
		return nil, invalid
	}
	return values, nil
}

func themeCSS(values map[string]int) []byte {
	if len(values) == 0 {
		return nil
	}
	var css strings.Builder
	css.WriteString(":root {\n")
	for _, key := range []string{"radius", "gap", "pad", "rail"} {
		if n := values[key]; n != 0 {
			fmt.Fprintf(&css, "  --ha-%s: %dpx;\n", key, n)
		}
	}
	css.WriteString("}\n")
	return []byte(css.String())
}
