package report

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// section is a renderer-neutral part of a report. Text and Markdown lay
// out the same sections.
type section struct {
	title  string
	blocks []block
}

// block is either a table or a list of lines.
type block struct {
	tbl   *table
	lines []string
}

type table struct {
	caption string
	head    []string
	// align has one 'l' or 'r' per column, missing columns align left.
	align string
	rows  [][]string
}

func (t *table) add(cells ...string) { t.rows = append(t.rows, cells) }

func (s *section) addTable(t *table) {
	if len(t.rows) > 0 {
		s.blocks = append(s.blocks, block{tbl: t})
	}
}

func (s *section) addLines(lines ...string) {
	if len(lines) > 0 {
		s.blocks = append(s.blocks, block{lines: lines})
	}
}

func writeSections(w io.Writer, what string, secs []section, markdown bool, heading string) error {
	var b strings.Builder
	if markdown && heading != "" {
		fmt.Fprintf(&b, "# %s\n\n", heading)
	}
	for _, s := range secs {
		if len(s.blocks) == 0 {
			continue
		}
		if markdown {
			renderMarkdownSection(&b, s)
		} else {
			renderTextSection(&b, s)
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write %s: %w", what, err)
	}
	return nil
}

func renderTextSection(b *strings.Builder, s section) {
	b.WriteString(s.title)
	b.WriteByte('\n')
	for _, bl := range s.blocks {
		for _, l := range bl.lines {
			b.WriteString("  ")
			b.WriteString(l)
			b.WriteByte('\n')
		}
		if bl.tbl != nil {
			renderTextTable(b, bl.tbl)
		}
	}
	b.WriteByte('\n')
}

func renderTextTable(b *strings.Builder, t *table) {
	if t.caption != "" {
		b.WriteString("  ")
		b.WriteString(t.caption)
		b.WriteByte('\n')
	}
	widths := make([]int, len(t.head))
	for _, row := range append([][]string{t.head}, t.rows...) {
		for i, c := range row {
			if i < len(widths) {
				widths[i] = max(widths[i], utf8.RuneCountInString(c))
			}
		}
	}
	for _, row := range append([][]string{t.head}, t.rows...) {
		var line strings.Builder
		line.WriteString("  ")
		for i, c := range row {
			if i >= len(widths) {
				break
			}
			if i > 0 {
				line.WriteString("  ")
			}
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c))
			if i < len(t.align) && t.align[i] == 'r' {
				line.WriteString(pad + c)
			} else {
				line.WriteString(c + pad)
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
}

func renderMarkdownSection(b *strings.Builder, s section) {
	fmt.Fprintf(b, "## %s\n\n", s.title)
	for _, bl := range s.blocks {
		for _, l := range bl.lines {
			fmt.Fprintf(b, "- %s\n", mdEscape(l))
		}
		if len(bl.lines) > 0 {
			b.WriteByte('\n')
		}
		if bl.tbl != nil {
			renderMarkdownTable(b, bl.tbl)
		}
	}
}

func renderMarkdownTable(b *strings.Builder, t *table) {
	if t.caption != "" {
		fmt.Fprintf(b, "### %s\n\n", t.caption)
	}
	writeRow := func(cells []string) {
		b.WriteString("|")
		for i := range t.head {
			c := ""
			if i < len(cells) {
				c = cells[i]
			}
			b.WriteString(" " + mdEscape(c) + " |")
		}
		b.WriteByte('\n')
	}
	writeRow(t.head)
	b.WriteString("|")
	for i := range t.head {
		if i < len(t.align) && t.align[i] == 'r' {
			b.WriteString("---:|")
		} else {
			b.WriteString("---|")
		}
	}
	b.WriteByte('\n')
	for _, row := range t.rows {
		writeRow(row)
	}
	b.WriteByte('\n')
}

func mdEscape(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ", "\r", " ").Replace(s)
}

// oneLine flattens s to a single line of at most n runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-3]) + "..."
}
