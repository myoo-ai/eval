package skillset

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Finding is one lint result for a skill.
type Finding struct {
	Severity string `json:"severity"`
	Skill    string `json:"skill"`
	Msg      string `json:"message"`
}

// Limits from the Agent Skills specification and Anthropic's authoring
// guidance.
const (
	MaxDescription = 1024
	MaxBodyLines   = 500
	MaxNameLength  = 64
)

var namePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Lint checks frontmatter and size of every skill in the set.
func (s *Set) Lint() []Finding {
	var out []Finding
	add := func(sev string, sk Skill, format string, args ...any) {
		out = append(out, Finding{Severity: sev, Skill: sk.Name, Msg: fmt.Sprintf(format, args...)})
	}
	seen := map[string]bool{}
	for _, sk := range s.Skills {
		if sk.FrontmatterErr != "" {
			add("error", sk, "SKILL.md frontmatter: %s", sk.FrontmatterErr)
			continue
		}
		if seen[sk.Name] {
			add("error", sk, "another skill has the same name, harnesses load only one of them")
		}
		seen[sk.Name] = true
		if sk.Name != sk.DirName {
			add("error", sk, "name %q does not match its directory %q", sk.Name, sk.DirName)
		}
		if len(sk.Name) > MaxNameLength || !namePattern.MatchString(sk.Name) {
			add("error", sk, "name must be lowercase letters, digits and single hyphens, up to %d characters", MaxNameLength)
		}
		switch n := len(sk.Description); {
		case n == 0:
			add("error", sk, "description is empty, harnesses pick skills by their description")
		case n > MaxDescription:
			add("error", sk, "description has %d characters, the limit is %d", n, MaxDescription)
		}
		if sk.Lines > MaxBodyLines {
			add("warning", sk, "SKILL.md has %d lines, move detail into references/ and keep it under %d", sk.Lines, MaxBodyLines)
		}
	}
	return out
}

// Neighbor is a pair of skills whose descriptions share many words. Such
// pairs deserve near-miss trigger cases, where a request for one must not
// load the other.
type Neighbor struct {
	A, B    string
	Overlap float64
}

// Neighbors lists skill pairs whose description word overlap (Jaccard) is
// at least threshold, most similar first.
func (s *Set) Neighbors(threshold float64) []Neighbor {
	words := make([]map[string]bool, len(s.Skills))
	for i, sk := range s.Skills {
		words[i] = wordSet(sk.Description)
	}
	var out []Neighbor
	for i := range s.Skills {
		for j := i + 1; j < len(s.Skills); j++ {
			if o := jaccard(words[i], words[j]); o >= threshold {
				out = append(out, Neighbor{A: s.Skills[i].Name, B: s.Skills[j].Name, Overlap: o})
			}
		}
	}
	slices.SortFunc(out, func(a, b Neighbor) int {
		switch {
		case a.Overlap > b.Overlap:
			return -1
		case a.Overlap < b.Overlap:
			return 1
		}
		return strings.Compare(a.A+a.B, b.A+b.B)
	})
	return out
}

var stopwords = map[string]bool{"the": true, "a": true, "an": true, "and": true, "or": true, "of": true, "to": true, "in": true, "for": true, "with": true, "when": true, "use": true, "user": true, "asks": true, "is": true, "on": true, "it": true, "this": true, "that": true, "as": true, "by": true, "from": true, "be": true, "are": true, "about": true, "into": true, "any": true}

func wordSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	}) {
		if len(w) > 2 && !stopwords[w] {
			out[w] = true
		}
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}
