package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"app/services"
)

func writeAudioNotFound(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"message": "Audio file not found."})
}

// AudioServeHTTP streams validated library audio with Range and HEAD support.
func AudioServeHTTP(w http.ResponseWriter, r *http.Request) {
	svc := services.From(r.Context())

	libraryID := r.PathValue("id")
	trackID, err := strconv.ParseInt(r.PathValue("track"), 10, 64)
	if err != nil || trackID <= 0 {
		writeAudioNotFound(w, r)
		return
	}

	service, _, err := svc.GetLibrary(libraryID)
	if err != nil || service == nil {
		writeAudioNotFound(w, r)
		return
	}

	track, err := service.GetTrack(trackID)
	if err != nil || track == nil {
		writeAudioNotFound(w, r)
		return
	}

	file, snapshot, err := service.OpenAudioFile(trackID)
	if err != nil {
		writeAudioNotFound(w, r)
		return
	}
	defer file.Close()

	filename := track.Filename
	if strings.TrimSpace(filename) == "" {
		filename = filepath.Base(track.Path)
	}
	header := w.Header()
	header.Set("Content-Type", mimeForPath(track.Path))
	header.Set("Accept-Ranges", "bytes")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")

	modTime := time.Unix(0, snapshot.MtimeNs).UTC()
	if snapshot.MtimeNs == 0 {
		modTime = time.Unix(0, int64(snapshot.Mtime*1e9)).UTC()
	}
	http.ServeContent(w, r, filename, modTime, file)
}
