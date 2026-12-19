// Turns archive pages (HTML, PDF) into clean text chunks for the knowledge index.
package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type section struct{ title, text string }

type chunk struct{ section, text string }

func extract(mime string, data []byte) (title string, secs []section, err error) {
	defer func() { // both parsers read untrusted files; one bad page must not stop the index
		if r := recover(); r != nil {
			err = fmt.Errorf("unreadable: %v", r)
		}
	}()
	if mime == "application/pdf" {
		secs, err = pdfSections(data)
		return "", secs, err
	}
	return htmlSections(data)
}

func pdfSections(data []byte) ([]section, error) {
	if len(data) > 9 && bytes.HasPrefix(data, []byte("%PDF-")) {
		data = bytes.Clone(data) // the library insists on this exact header; many real files have a space or comment there
		copy(data, "%PDF-1.7\n")
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var secs []section
	var firstErr error
	for i := 1; i <= r.NumPage(); i++ {
		text, err := pdfPage(r, i)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if text = tidy(text); text != "" {
			secs = append(secs, section{fmt.Sprintf("page %d", i), text})
		}
	}
	if len(secs) == 0 {
		return nil, firstErr
	}
	return secs, nil // a book with one damaged page is still worth having
}

func pdfPage(r *pdf.Reader, i int) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unreadable: %v", r)
		}
	}()
	return r.Page(i).GetPlainText(nil)
}

// Page furniture. Superscript references go too: "[1]" in the text would look like one of our citations.
var (
	skipTags = map[atom.Atom]bool{atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Nav: true,
		atom.Footer: true, atom.Svg: true, atom.Form: true, atom.Button: true, atom.Select: true, atom.Iframe: true, atom.Head: true}
	skipClass = regexp.MustCompile(`(^|\s)(navbox\S*|mw-editsection|(mw-ref )?reference|mw-references\S*|references|reflist|toc|noprint|metadata|ambox|sistersitebox|catlinks)(\s|$)`)
	blockTags = map[atom.Atom]bool{atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Ul: true, atom.Ol: true, atom.Dl: true,
		atom.Dt: true, atom.Dd: true, atom.Table: true, atom.Tr: true, atom.Caption: true, atom.Blockquote: true, atom.Pre: true, atom.Figure: true,
		atom.Figcaption: true, atom.Br: true, atom.Hr: true, atom.Details: true, atom.Summary: true, atom.Li: true, atom.Header: true, atom.Aside: true}
	spaces = regexp.MustCompile(`[^\S\n]+`)
	breaks = regexp.MustCompile(` ?\n[ \n]*`)
)

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	for c := range n.Descendants() {
		if c.Type == html.ElementNode && match(c) {
			return c
		}
	}
	return nil
}

// htmlSections splits a page at its headings; a section's title is its heading path, "Dosage > Children".
func htmlSections(data []byte) (title string, secs []section, err error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", nil, err
	}
	if t := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Title }); t != nil && t.FirstChild != nil {
		title = tidy(t.FirstChild.Data)
	}
	root := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Main || attr(n, "role") == "main" })
	if root == nil {
		root = doc
	}

	var buf strings.Builder
	var path [7]string // current heading text per level; h1 is the page title, so it stays out of the path
	flush := func() {
		if text := tidy(buf.String()); text != "" {
			var parts []string
			for _, h := range path[2:] {
				if h != "" {
					parts = append(parts, h)
				}
			}
			secs = append(secs, section{strings.Join(parts, " > "), text})
		}
		buf.Reset()
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			buf.WriteString(strings.ReplaceAll(n.Data, "\n", " "))
			return
		}
		if n.Type == html.ElementNode {
			if skipTags[n.DataAtom] || skipClass.MatchString(attr(n, "class")) || attr(n, "role") == "navigation" || attr(n, "role") == "banner" {
				return
			}
			switch n.DataAtom {
			case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
				flush()
				for c := range n.ChildNodes() {
					walk(c)
				}
				level := int(n.Data[1] - '0')
				path[level] = strings.ReplaceAll(tidy(buf.String()), "\n", " ")
				clear(path[level+1:])
				buf.Reset()
				return
			case atom.Img: // formulas are images with the source as alt text
				if strings.Contains(attr(n, "class"), "math") {
					buf.WriteString(" " + attr(n, "alt") + " ")
				}
			case atom.Li:
				buf.WriteString("\n- ")
			case atom.Td, atom.Th:
				buf.WriteString(" | ")
			}
		}
		for c := range n.ChildNodes() {
			walk(c)
		}
		if blockTags[n.DataAtom] {
			buf.WriteString("\n")
		}
	}
	walk(root)
	flush()
	return title, secs, nil
}

func tidy(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	return strings.TrimSpace(breaks.ReplaceAllString(spaces.ReplaceAllString(s, " "), "\n"))
}

// chunks packs sections into pieces of at most size characters, breaking at paragraphs and, once a piece
// is half full, at headings. When a section is cut, the next piece repeats up to overlap characters of it.
func chunks(secs []section, size, overlap int) []chunk {
	var out []chunk
	var cur []string
	var length int
	var title string
	emit := func() {
		if len(cur) > 0 {
			out = append(out, chunk{title, strings.Join(cur, "\n")})
		}
		cur, length = nil, 0
	}
	add := func(p string) { cur = append(cur, p); length += len(p) + 1 }
	for _, s := range secs {
		if length > size/2 {
			emit()
		}
		if len(cur) == 0 {
			title = s.title
		} else if s.title != "" {
			add("## " + s.title)
		}
		for _, p := range strings.Split(s.text, "\n") {
			for _, p := range split(p, size-overlap-1) {
				if length+len(p) > size && len(cur) > 0 {
					tail, n := []string{}, 0
					for i := len(cur) - 1; i >= 0 && n+len(cur[i])+1 <= overlap; i-- {
						tail, n = append([]string{cur[i]}, tail...), n+len(cur[i])+1
					}
					emit()
					title, cur, length = s.title, tail, n
				}
				add(p)
			}
		}
	}
	emit()
	return out
}

// split cuts an overlong paragraph at the last sentence end, else space, else character boundary that fits.
func split(p string, limit int) []string {
	var out []string
	for len(p) > limit {
		cut := strings.LastIndex(p[:limit], ". ") + 1
		if cut < limit/2 {
			cut = strings.LastIndex(p[:limit], " ")
		}
		if cut < limit/2 {
			for cut = limit; !utf8.RuneStart(p[cut]); cut-- {
			}
		}
		out = append(out, strings.TrimSpace(p[:cut]))
		p = strings.TrimSpace(p[cut:])
	}
	return append(out, p)
}
