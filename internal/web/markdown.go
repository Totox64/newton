package web

import (
	"bytes"
	"html/template"
	"net/url"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	gmtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// md rend le Markdown écrit par les agents. Ce texte n'est jamais digne de confiance :
// le HTML brut est supprimé (comportement par défaut du rendu), les liens ne gardent que les adresses
// permises (voir safeURL), et aucune image n'est chargée.
var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(safeNodes{}, 100))),
)

// markdown rend un texte Markdown en HTML sûr.
func markdown(src string) template.HTML {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(buf.String())
}

// pieceSet holds the pieces of a ticket that its sheet may link to.
type pieceSet struct {
	Ticket int64
	Names  map[string]bool
}

// newPieceSet gathers the names listed by server.pieces.
func newPieceSet(ticket int64, lists ...[]string) pieceSet {
	set := pieceSet{Ticket: ticket, Names: map[string]bool{}}
	for _, list := range lists {
		for _, name := range list {
			set.Names[name] = true
		}
	}
	return set
}

// partMarkdown renders the text of a part like markdown, and turns each inline code that is exactly the name of a
// piece into a link to it. The address is built from the ticket and the name, never from what the agent wrote.
func partMarkdown(src string, pieces pieceSet) template.HTML {
	source := []byte(src)
	doc := md.Parser().Parse(gmtext.NewReader(source))
	linkPieces(doc, source, pieces)
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, source, doc); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(buf.String())
}

// linkPieces wraps the code spans naming a piece in a pieceLink. Links and images are left as they are: no link is
// nested in another.
func linkPieces(doc ast.Node, source []byte, pieces pieceSet) {
	var spans []ast.Node
	// The walker never fails.
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n.Kind() {
		case ast.KindLink, ast.KindImage:
			return ast.WalkSkipChildren, nil
		case ast.KindCodeSpan:
			if entering {
				spans = append(spans, n)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	// The tree is changed once the walk is over.
	for _, span := range spans {
		name := codeText(span, source)
		if !pieces.Names[name] {
			continue
		}
		link := &pieceLink{
			href:  "/tickets/" + strconv.FormatInt(pieces.Ticket, 10) + "/pieces/" + url.PathEscape(name),
			image: isImage(name),
		}
		span.Parent().ReplaceChild(span.Parent(), span, link)
		link.AppendChild(link, span)
	}
}

// codeText reads a code span as it is displayed: all its segments (a table splits them at each « \| »), a line
// break counting as a space.
func codeText(span ast.Node, source []byte) string {
	var b strings.Builder
	for c := span.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			v := string(t.Segment.Value(source))
			if line, broken := strings.CutSuffix(v, "\n"); broken {
				v = line + " "
			}
			b.WriteString(v)
		}
	}
	return b.String()
}

// pieceLink is the link around the name of a piece.
type pieceLink struct {
	ast.BaseInline
	href  string
	image bool // opened in the full-window view
}

var kindPieceLink = ast.NewNodeKind("PieceLink")

func (*pieceLink) Kind() ast.NodeKind { return kindPieceLink }

func (n *pieceLink) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"href": n.href}, nil)
}

func renderPieceLink(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*pieceLink)
	if !entering {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	w.WriteString(`<a class="piece" href="`)
	w.Write(util.EscapeHTML([]byte(n.href))) // PathEscape keeps « & »
	w.WriteString(`" target="_blank" rel="noopener" data-usage="ouvrir_piece"`)
	if n.image {
		w.WriteString(" data-image")
	}
	w.WriteString(">")
	return ast.WalkContinue, nil
}

// safeNodes remplace le rendu des images et des liens, et rend les liens vers les pièces.
type safeNodes struct{}

func (safeNodes) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, renderImage)
	reg.Register(ast.KindLink, renderLink)
	reg.Register(ast.KindAutoLink, renderAutoLink)
	reg.Register(kindPieceLink, renderPieceLink)
}

// renderImage n'écrit que le texte alternatif : une image dans une fiche ferait appeler une adresse
// choisie par l'agent dès l'ouverture de la page. Les captures sont montrées à part, depuis les pièces.
func renderImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		w.Write(util.EscapeHTML(node.Text(source)))
	}
	return ast.WalkSkipChildren, nil
}

func renderLink(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	if !entering {
		w.WriteString("</a>")
		return ast.WalkContinue, nil
	}
	openLink(w, n.Destination)
	return ast.WalkContinue, nil
}

func renderAutoLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.AutoLink)
	if !entering {
		return ast.WalkContinue, nil
	}
	url := n.URL(source)
	label := n.Label(source)
	if n.AutoLinkType == ast.AutoLinkEmail {
		url = append([]byte("mailto:"), url...)
	}
	openLink(w, url)
	w.Write(util.EscapeHTML(label))
	w.WriteString("</a>")
	return ast.WalkContinue, nil
}

// openLink écrit la balise ouvrante d'un lien. Une adresse qui n'est pas permise est vidée.
func openLink(w util.BufWriter, dest []byte) {
	w.WriteString(`<a href="`)
	w.Write(util.EscapeHTML(safeURL(dest)))
	w.WriteString(`" rel="noopener noreferrer">`)
}

// safeURL rend l'adresse d'un lien telle qu'elle sera écrite, ou rien si elle n'est pas permise.
// Sont permis : le web (http, https), le courrier (mailto) et les adresses relatives.
// Le contrôle porte sur l'adresse une fois ses entités et ses échappements résolus, c'est-à-dire
// sur ce que le navigateur lira : « &#106;avascript: » est bien « javascript: ».
func safeURL(dest []byte) []byte {
	u := util.URLEscape(dest, true)
	for i, c := range u {
		switch c {
		case ':':
			switch strings.ToLower(string(u[:i])) {
			case "http", "https", "mailto":
				return u
			}
			return nil
		case '/', '?', '#':
			return u // adresse relative : pas de protocole
		}
	}
	return u
}
