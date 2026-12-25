package web

import (
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxAttachments    = 10
	maxAttachmentSize = 50 << 20 // 50 Mo = 50 × 1024 × 1024 octets
	// maxUploadBody est le plafond de toute la requête : 10 fichiers de 50 Mo et 1 Mo de champs.
	maxUploadBody = maxAttachments*maxAttachmentSize + 1<<20
)

// attachExt est l'ensemble des extensions acceptées : images, texte, PDF et code source.
var attachExt = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(`png jpg jpeg webp gif txt md log json csv yaml html pdf
		go py js ts jsx tsx java c h cpp hpp rs rb php sh css sql xml yml toml ini kt swift cs`) {
		m["."+e] = true
	}
	return m
}()

// attachExtList donne les extensions acceptées, triées, pour le gabarit et les messages.
func attachExtList() []string {
	var l []string
	for e := range attachExt {
		l = append(l, strings.TrimPrefix(e, "."))
	}
	sort.Strings(l)
	return l
}

// attachLimits est la ligne qui dit les bornes, dans la modale.
func attachLimits() string {
	return fmt.Sprintf("Types acceptés : images (png, jpg, jpeg, webp, gif), texte (txt, md, log, json, csv, yaml, html), PDF et code source. %d fichiers au plus, %d Mo au plus par fichier.",
		maxAttachments, maxAttachmentSize>>20)
}

// attachAccept est la valeur de l'attribut accept du champ fichier.
func attachAccept() string {
	l := attachExtList()
	for i := range l {
		l[i] = "." + l[i]
	}
	return strings.Join(l, ",")
}

// attachName ramène un nom envoyé par le navigateur à un nom sûr, ou dit qu'il est inutilisable.
func attachName(raw string) (string, bool) {
	name := filepath.Base(strings.ReplaceAll(raw, `\`, "/"))
	return name, safePiece(name)
}

// checkAttachments juge les fichiers envoyés, sans rien écrire. Il rend les noms sûrs, dans l'ordre,
// ou le message du premier refus. kept names the pieces the ticket keeps: they count in the limit and in the duplicates.
func checkAttachments(files []*multipart.FileHeader, kept ...string) (names []string, msg string) {
	if n := len(files) + len(kept); len(files) > 0 && n > maxAttachments {
		return nil, fmt.Sprintf("%d fichiers joints : la limite est de %d fichiers par ticket.", n, maxAttachments)
	}
	seen := map[string]bool{}
	for _, name := range kept {
		seen[strings.ToLower(name)] = true
	}
	for _, fh := range files {
		name, ok := attachName(fh.Filename)
		if !ok {
			return nil, fmt.Sprintf("Le nom de fichier « %s » n'est pas utilisable : il doit être non vide et ne pas commencer par un point.", fh.Filename)
		}
		if !attachExt[strings.ToLower(filepath.Ext(name))] {
			return nil, fmt.Sprintf("Le fichier « %s » n'est pas d'un type accepté. Types acceptés : %s.", name, strings.Join(attachExtList(), ", "))
		}
		if fh.Size > maxAttachmentSize {
			return nil, fmt.Sprintf("Le fichier « %s » dépasse %d Mo, la limite par fichier.", name, maxAttachmentSize>>20)
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fmt.Sprintf("Deux fichiers portent le nom « %s ». Renomme-en un avant de les joindre.", name)
		}
		seen[key] = true
		names = append(names, name)
	}
	return names, ""
}

// stageAttachments écrit les fichiers (déjà validés) dans dir, en lecture seule.
func stageAttachments(files []*multipart.FileHeader, names []string, dir string) error {
	for i, fh := range files {
		if err := writeAttachment(fh, filepath.Join(dir, names[i])); err != nil {
			return err
		}
	}
	return nil
}

func writeAttachment(fh *multipart.FileHeader, path string) error {
	src, err := fh.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
