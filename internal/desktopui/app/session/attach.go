package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// ImageExts are the file types the chat can attach (the daemon's op upload
// list, proto.UploadExts).
var ImageExts = proto.UploadExts

// ImageExt returns the upload extension of a file name ("png", "jpg"...), ""
// when it is not an image the daemon accepts.
func ImageExt(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if slices.Contains(ImageExts, ext) {
		return ext
	}
	return ""
}

// AppendPath adds an uploaded file's path to a draft on its own line, so the
// text sent to the agent names the image.
func AppendPath(draft, path string) string {
	if draft != "" && !strings.HasSuffix(draft, "\n") {
		draft += "\n"
	}
	return draft + path + " "
}

// clipboardImage returns the PNG on the clipboard, nil when there is none
// (text on the clipboard wins: a normal paste). UI thread only.
func clipboardImage(svc ui.Services) []byte {
	if !slices.Contains(svc.ClipboardFormats(), transfer.PNG) || svc.ReadClipboard() != "" {
		return nil
	}
	b, err := svc.ReadClipboardData(transfer.PNG).Read(transfer.PNG)
	if err != nil || len(b) == 0 {
		return nil
	}
	return b
}

// pasteDir is where clipboard images wait for their upload: a directory of
// the app in the user's cache (0700), files 0600, removed after the upload.
func pasteDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "agentd-desktop", "paste")
	return dir, os.MkdirAll(dir, 0o700)
}

// attachClipboard saves a clipboard image to a temporary file and attaches it.
func (v *View) attachClipboard(s backend.Session, png []byte) {
	dir, err := pasteDir()
	if err == nil {
		name := filepath.Join(dir, fmt.Sprintf("paste-%d.png", time.Now().UnixNano()))
		if err = os.WriteFile(name, png, 0o600); err == nil {
			v.attachFile(s, name, true)
			return
		}
	}
	v.a.Toasts.Error("No se pudo guardar la imagen del portapapeles", err.Error())
}

// pickImage asks for an image file (app.Context.PickFile) and attaches it.
func (v *View) pickImage(s backend.Session) {
	if v.a.PickFile == nil {
		v.a.Toasts.Info("Este equipo no puede abrir el selector de ficheros")
		return
	}
	a := v.a
	a.Go(func(context.Context) {
		path, ok := a.PickFile("Adjuntar imagen", ImageExts)
		if ok && path != "" {
			a.Update(func() { v.attachFile(s, path, false) })
		}
	})
}

// attachFile uploads an image file to the session's host (op upload) and adds
// the path it got there to the draft. remove deletes the local file after the
// upload (the app's own temporary copy).
func (v *View) attachFile(s backend.Session, path string, remove bool) {
	if v.uploading {
		return
	}
	ext := ImageExt(path)
	if ext == "" {
		v.a.Toasts.Error("Formato no admitido", "Usa png, jpg, jpeg, webp o gif")
		return
	}
	v.uploading = true
	a := v.a
	a.Go(func(ctx context.Context) {
		res, err := upload(ctx, a, s, path, ext, remove)
		a.Update(func() {
			v.uploading = false
			if err != nil {
				a.Toasts.Error("No se pudo adjuntar la imagen", app.ErrorText(err))
				return
			}
			v.draft = AppendPath(v.draft, res.Path)
			// The view may be gone (another page): keep the stored draft in step.
			a.Drafts.Set(v.key, v.draft)
			v.focusDraft = true
		})
	})
}

func upload(ctx context.Context, a *app.Context, s backend.Session, path, ext string, remove bool) (*proto.UploadResult, error) {
	if remove {
		defer os.Remove(path)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Size() > proto.MaxUploadBytes {
		return nil, fmt.Errorf("la imagen pesa %.1f MB y el máximo es %.1f MB", float64(fi.Size())/1e6, float64(proto.MaxUploadBytes)/1e6)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("no es un fichero")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return a.Backend.Upload(ctx, s, ext, data)
}
