package session_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/session"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const docsSession = "/agents/s/estudio/agentd/claude@docs"

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 64)...)

func TestImageExt(t *testing.T) {
	for in, want := range map[string]string{"a.PNG": "png", "b.jpeg": "jpeg", "c.webp": "webp", "d.txt": "", "e": ""} {
		if got := session.ImageExt(in); got != want {
			t.Errorf("ImageExt(%q) = %q, want %q", in, got, want)
		}
	}
	if got := session.AppendPath("hola", "/x/a.png"); got != "hola\n/x/a.png " {
		t.Errorf("AppendPath %q", got)
	}
}

func TestAttachPickedFileUploadsAndAddsPath(t *testing.T) {
	e := apptest.New(t, docsSession, 1400, 900)
	img := filepath.Join(t.TempDir(), "captura.png")
	if err := os.WriteFile(img, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	e.A.PickFile = func(string, []string) (string, bool) { return img, true }
	e.Click("Adjuntar imagen")
	_ = e.UI.ChooseMenuItem("Elegir imagen…")
	e.Settle()
	if !e.Eventually(2*time.Second, func() bool { return len(e.F.Uploads()) == 1 }) {
		t.Fatalf("no upload; texts %q", e.UI.Texts())
	}
	if u := e.F.Uploads()[0]; u.Ext != "png" || u.Size != len(pngBytes) {
		t.Errorf("upload %+v", u)
	}
	e.Settle()
	if got := e.A.Drafts.Get("estudio/agentd/claude@docs"); !strings.Contains(got, "/tmp/agentd-fake-uploads/claude@docs/1.png") {
		t.Errorf("draft %q", got)
	}
	// The path goes to the agent in the prompt.
	e.UI.Key(0, ui.KeyEnter)
	e.Settle()
	var sent string
	for _, a := range e.F.Acts() {
		if a.Args.Action == "prompt" {
			sent = a.Args.Text
		}
	}
	if !strings.Contains(sent, "agentd-fake-uploads") {
		t.Errorf("prompt %q", sent)
	}
}

func TestAttachClipboardImageUsesTempFile(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	e := apptest.New(t, docsSession, 1400, 900)
	e.UI.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	e.Click("Adjuntar imagen")
	_ = e.UI.ChooseMenuItem("Pegar imagen del portapapeles")
	e.Settle()
	if !e.Eventually(2*time.Second, func() bool { return len(e.F.Uploads()) == 1 }) {
		t.Fatalf("no upload; texts %q", e.UI.Texts())
	}
	// The temporary copy is gone once uploaded.
	e.Settle()
	left, _ := filepath.Glob(filepath.Join(cache, "agentd-desktop", "paste", "*"))
	if len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestAttachRejectsNonImage(t *testing.T) {
	e := apptest.New(t, docsSession, 1400, 900)
	f := filepath.Join(t.TempDir(), "notas.txt")
	_ = os.WriteFile(f, []byte("x"), 0o600)
	e.A.PickFile = func(string, []string) (string, bool) { return f, true }
	e.Click("Adjuntar imagen")
	_ = e.UI.ChooseMenuItem("Elegir imagen…")
	e.Settle()
	e.Settle()
	if len(e.F.Uploads()) != 0 {
		t.Error("non-image uploaded")
	}
}

func TestCtrlVPastesClipboardImage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	e := apptest.New(t, docsSession, 1400, 900)
	e.UI.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	e.Click("Mensaje para el agente")
	e.UI.Key(ui.Ctrl, ui.KeyV)
	if !e.Eventually(2*time.Second, func() bool { return len(e.F.Uploads()) == 1 }) {
		t.Fatalf("Ctrl+V did not attach; texts %q", e.UI.Texts())
	}
}
