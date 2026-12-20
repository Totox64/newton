package web

import (
	"bytes"
	"html/template"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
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

// safeNodes remplace le rendu des images et des liens.
type safeNodes struct{}

func (safeNodes) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindImage, renderImage)
	reg.Register(ast.KindLink, renderLink)
	reg.Register(ast.KindAutoLink, renderAutoLink)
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
