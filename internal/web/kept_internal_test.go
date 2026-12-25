package web

import (
	"fmt"
	"mime/multipart"
	"strings"
	"testing"
)

// The limits of the attachments apply to what the ticket will hold: the kept pieces and the new files.
func TestCheckAttachmentsCountsKeptPieces(t *testing.T) {
	t.Parallel()
	var kept []string
	for i := range maxAttachments {
		kept = append(kept, fmt.Sprintf("f%d.png", i))
	}
	one := func(name string) []*multipart.FileHeader { return []*multipart.FileHeader{{Filename: name, Size: 1}} }
	for _, c := range []struct {
		name string
		kept []string
		file string
		want string // part of the refusal, empty when accepted
	}{
		{"nine and one", kept[:9], "new.png", ""},
		{"ten and one", kept, "new.png", "11 fichiers"},
		{"same name, other case", []string{"Trace.LOG"}, "trace.log", "Deux fichiers portent le nom « trace.log »"},
	} {
		_, msg := checkAttachments(one(c.file), c.kept...)
		if (c.want == "") != (msg == "") || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", c.name, msg)
		}
	}
}
