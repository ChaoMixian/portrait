package plugin

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExtractBunArchive(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	name := "bun-darwin-aarch64/bun"
	executable := "bun"
	if runtime.GOOS == "windows" {
		name = "bun-windows-x64/bun.exe"
		executable = "bun.exe"
	}
	member, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = member.Write([]byte("verified bun"))
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "bun-runtime.zip")
	checksumPath := filepath.Join(dir, "bun-runtime.sha256")
	if err = os.WriteFile(archivePath, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive.Bytes())
	if err = os.WriteFile(checksumPath, []byte(hex.EncodeToString(digest[:])+"  bun-runtime.zip\n"), 0600); err != nil {
		t.Fatal(err)
	}
	target, err := extractBunArchive(archivePath, checksumPath, t.TempDir(), executable)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "verified bun" {
		t.Fatalf("extracted Bun = %q, %v", content, err)
	}
	if err = os.WriteFile(checksumPath, []byte("bad\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = extractBunArchive(archivePath, checksumPath, t.TempDir(), executable); err == nil {
		t.Fatal("invalid checksum accepted")
	}
}
