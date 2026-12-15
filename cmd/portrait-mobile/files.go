//go:build android || ios

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"portrait/internal/mobile"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// ExportFile copies a remote file into the app sandbox and presents the native
// share sheet. Never hand a gateway token or a private mesh URL to another app.
func (*MobileService) ExportFile(nodeID, path string) error {
	connection, err := mobile.ReadConnection(dataDir())
	if err != nil {
		return err
	}
	target := connection.URL + "/api/nodes/" + url.PathEscape(nodeID) + "/files/content?path=" + url.QueryEscape(path)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+connection.Token)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("export failed: HTTP %d", response.StatusCode)
	}
	storage := application.Mobile.StoragePath()
	if storage == "" {
		return errors.New("mobile storage is unavailable")
	}
	root := filepath.Join(storage, "exports")
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	// Expire copies left by prior shares; do not remove a current share's files.
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if info, e := entry.Info(); e == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
	dir, err := os.MkdirTemp(root, "share-")
	if err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	name := filepath.Base(strings.ReplaceAll(path, "\\", "/"))
	if name == "." || name == "/" || name == "" {
		name = "download"
	}
	destination := filepath.Join(dir, name)
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	const maxExportSize = 256 << 20
	n, copyErr := io.Copy(file, io.LimitReader(response.Body, maxExportSize+1))
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxExportSize {
		return errors.New("mobile export is limited to 256 MiB per file")
	}
	payload, _ := json.Marshal(map[string]string{"file": destination, "url": (&url.URL{Scheme: "file", Path: destination}).String()})
	application.Mobile.Share(string(payload))
	success = true
	return nil
}
