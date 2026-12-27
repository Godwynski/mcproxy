package launcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode"
	"unicode/utf8"

	"mcproxy/internal/proxy"
)

const maxBackupBytes = 8 << 20 // 8 MiB

// backupController is implemented by the proxy: it owns every store a backup covers.
type backupController interface {
	ExportBackup() proxy.Backup
	RestoreBackup(b proxy.Backup, parts []string) (proxy.BackupResult, error)
	UndoBackup() (proxy.BackupResult, error)
}

var _ backupController = (*proxy.Proxy)(nil)

func (h *handler) backups(w http.ResponseWriter) (backupController, bool) {
	c, ok := h.runtime.(backupController)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "Backups need the running proxy.")
	}
	return c, ok
}

func (h *handler) getBackup(w http.ResponseWriter, _ *http.Request) {
	c, ok := h.backups(w)
	if !ok {
		return
	}
	data, err := json.MarshalIndent(c.ExportBackup(), "", "  ")
	if err != nil {
		fail(w, http.StatusInternalServerError, "The backup could not be made: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="mcproxy-backup-`+time.Now().Format(time.DateOnly)+`.json"`)
	_, _ = w.Write(data)
}

// postBackup restores {"backup":{...},"parts":["binds",...]} (no parts = all the backup holds), or
// puts back the state from before the last restore with {"action":"undo"}.
func (h *handler) postBackup(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBackupBytes))
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		fail(w, http.StatusRequestEntityTooLarge, "That file is too large to be a backup.")
		return
	}
	var input struct {
		Action string          `json:"action"`
		Backup json.RawMessage `json:"backup"`
		Parts  *[]string       `json:"parts"`
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err != nil || d.Decode(&input) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		fail(w, http.StatusBadRequest, "Invalid backup request.")
		return
	}
	undo := input.Action == "undo"
	switch {
	case input.Action != "" && !undo:
		fail(w, http.StatusBadRequest, "Action must be undo, or left out to restore a backup.")
		return
	case undo && (input.Backup != nil || input.Parts != nil):
		fail(w, http.StatusBadRequest, "Undo takes no backup and no parts.")
		return
	case !undo && input.Backup == nil:
		fail(w, http.StatusBadRequest, "Choose a backup file.")
		return
	case input.Parts != nil && len(*input.Parts) == 0:
		fail(w, http.StatusBadRequest, "Choose at least one part to restore.")
		return
	}
	c, ok := h.backups(w)
	if !ok {
		return
	}
	var res proxy.BackupResult
	if undo {
		res, err = c.UndoBackup()
	} else {
		var b proxy.Backup
		if b, err = proxy.ParseBackup(input.Backup); err == nil {
			var parts []string
			if input.Parts != nil {
				parts = *input.Parts
			}
			res, err = c.RestoreBackup(b, parts)
		}
	}
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, proxy.ErrBadBackup):
			status = http.StatusBadRequest
		case errors.Is(err, proxy.ErrBackupBlocked):
			status = http.StatusConflict
		case errors.Is(err, proxy.ErrNoBackupUndo):
			status = http.StatusNotFound
		}
		fail(w, status, sentence(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": res.Restored, "warnings": res.Warnings})
}

// sentence makes an error text read as a message: a capital first and a full stop last.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:] + "."
}
