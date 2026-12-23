package web

import (
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"omaremote/internal/files"
	"omaremote/internal/i18n"
)

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	hidden := q.Get("hidden") == "1" || (q.Get("hidden") == "" && s.host.Config().Files.ShowHidden)
	l, err := files.List(q.Get("path"), hidden)
	if err != nil {
		s.fail(w, err)
		return
	}
	if l.Entries == nil {
		l.Entries = []files.Entry{}
	}
	writeJSON(w, http.StatusOK, l)
}

// handleFileLink makes a one-time download URL for a file or folder (zipped).
func (s *Server) handleFileLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	p, err := files.Clean(req.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := os.Stat(p)
	if err != nil {
		s.fail(w, err)
		return
	}
	name := filepath.Base(p)
	if st.IsDir() {
		name += ".zip"
	}
	tok := s.links.add(p)
	writeJSON(w, http.StatusOK, map[string]string{"url": s.prefix + "/api/dl/" + tok, "name": name})
}

func (s *Server) handleDownloadLink(w http.ResponseWriter, r *http.Request) {
	// Download managers ask with HEAD first; that must not use the link up.
	get := s.links.take
	if r.Method == http.MethodHead {
		get = s.links.peek
	}
	p, ok := get(r.PathValue("token"))
	if !ok {
		writeErr(w, http.StatusNotFound, "expired", s.t("err.link_expired"))
		return
	}
	st, err := os.Stat(p)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if st.IsDir() {
		name := files.SafeName(filepath.Base(p)) + ".zip"
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		if r.Method == http.MethodHead {
			return
		}
		err := files.WriteZip(w, p, 4<<30)
		s.audit("files.download", p+" (zip)", err)
		if err != nil {
			// The 200 is already out: break the connection, so the phone
			// reports a failed download instead of keeping half an archive.
			panic(http.ErrAbortHandler)
		}
		return
	}
	f, err := os.Open(p)
	if err != nil {
		writeErr(w, http.StatusForbidden, "denied", err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": files.SafeName(filepath.Base(p))}))
	if r.Method != http.MethodHead {
		s.audit("files.download", p, nil)
	}
	http.ServeContent(w, r, filepath.Base(p), st.ModTime(), f)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = s.host.Config().Files.UploadDir
	}
	limit := int64(s.host.Config().Files.MaxUploadMB) << 20
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		s.fail(w, errors.New("expected a multipart upload"))
		return
	}
	var saved []string
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}
		path, err := files.SaveUpload(dir, part.FileName(), part, limit)
		part.Close()
		s.audit("upload", path, err)
		if err != nil {
			s.fail(w, err)
			return
		}
		saved = append(saved, path)
	}
	if len(saved) == 0 {
		s.fail(w, i18n.Err("err.no_file"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved})
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	err := files.Mkdir(req.Path)
	s.audit("files.mkdir", req.Path, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	err := files.Rename(req.From, req.To)
	s.audit("files.rename", req.From+" → "+req.To, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	err := files.Trash(req.Path)
	s.audit("files.delete", req.Path, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleFileTelegram(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	n := s.host.Notifier()
	if n == nil {
		s.fail(w, i18n.Err("err.bot_down"))
		return
	}
	p, err := files.Clean(req.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	st, err := os.Stat(p)
	if err == nil && st.IsDir() {
		err = i18n.Err("err.folder_download")
	}
	if err == nil {
		// Captions are limited to 1024 characters.
		shown := p
		if r := []rune(shown); len(r) > 600 {
			shown = "…" + string(r[len(r)-600:])
		}
		caption := "📄 <code>" + html.EscapeString(shown) + "</code>"
		err = n.SendFile(p, caption)
	}
	s.audit("files.telegram", p, err)
	if err != nil {
		s.fail(w, fmt.Errorf("%v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
