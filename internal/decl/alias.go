package decl

import (
	"slices"
	"strings"
)

// aliases notes what the text says about each name that stands for a type: ""
// for one that isn't a template.
func (p *File) aliases(tokens []string) {
	note := func(name, text string) {
		if p.stands == nil {
			p.stands = map[string][]string{}
		}
		name = strings.Clone(name)
		p.stands[name] = append(p.stands[name], text)
	}
	from := 0
	for i := 0; i < len(tokens); i++ {
		switch tokens[i] {
		case ";", "{", "}":
			from = i + 1
		case "using", "typedef":
			end := i + 1
			for end < len(tokens) && tokens[end] != ";" {
				end++
			}
			said := tokens[i:end]
			if len(said) > 2 && said[0] == "using" && isName(said[1]) && slices.Contains(said, "=") {
				text := ""
				if slices.Contains(tokens[from:i], "template") {
					text = strings.Join(tokens[from:end], " ")
				}
				note(said[1], text)
			} else if said[0] == "typedef" {
				for _, t := range said[1:] { // one of them is the name
					if isName(t) {
						note(t, "")
					}
				}
			}
			i, from = end, end+1
		}
	}
}

// Template returns what the files say about an alias template, or "" if they
// say nothing, or use the name for anything else too.
func (v *View) Template(name string) string {
	if v == nil {
		return ""
	}
	var all []string
	for _, f := range v.files {
		if slices.Contains(f.stands[name], "") || slices.ContainsFunc(f.words[name], func(t string) bool { return strings.HasPrefix(t, "define ") }) {
			return ""
		}
		all = append(all, f.stands[name]...)
	}
	slices.Sort(all)
	return strings.Join(all, " ; ")
}

// Restated returns the aliases that are declared in another way now.
func Restated(old, new *View) map[string]bool {
	out := map[string]bool{}
	if old == nil || new == nil {
		return out
	}
	for _, v := range []*View{old, new} {
		for _, f := range v.files {
			for n := range f.stands {
				if _, known := out[n]; !known {
					out[n] = old.Template(n) != new.Template(n)
				}
			}
		}
	}
	return out
}

var builtin = strings.Fields("template class typename using const volatile signed unsigned bool char short int long float double void auto")

// Standard reports whether an alias template, as Template gives it, stands for
// a type of the standard library, so that nothing else in the project matters.
func Standard(text string) bool {
	t := strings.Fields(text)
	at := slices.Index(t, "using")
	if at < 0 || at+1 >= len(t) || slices.Contains(t, ";") {
		return false
	}
	own := []string{t[at+1]}
	for i := 1; i+1 < at; i++ {
		if isName(t[i]) && (isName(t[i-1]) || t[i-1] == "." || t[i-1] == "*") && slices.Contains([]string{",", ">", "="}, t[i+1]) {
			own = append(own, t[i])
		}
	}
	for i, n := range t {
		switch {
		case !isName(n) || slices.Contains(builtin, n) || n == "std" && i > 0 && t[i-1] != "::":
		case i > 1 && t[i-1] == "::":
			from := i
			for from > 1 && t[from-1] == "::" && isName(t[from-2]) {
				from -= 2
			}
			if t[from] != "std" {
				return false
			}
		case !slices.Contains(own, n):
			return false
		}
	}
	return true
}
