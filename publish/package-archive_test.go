package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveTimestampAndReproducibility(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"bin", "sql", "admin"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "admin", "index.html"), []byte("test"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	a, b := filepath.Join(out, "a.tar.gz"), filepath.Join(out, "b.tar.gz")
	for _, path := range []string{a, b} {
		if err := writeArchive(root, path); err != nil {
			t.Fatal(err)
		}
	}
	first, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("archive bytes differ for identical inputs")
	}
	gz, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	want := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	count := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !h.ModTime.Equal(want) {
			t.Fatalf("%s: timestamp = %s, want %s", h.Name, h.ModTime, want)
		}
		count++
	}
	if count != 4 {
		t.Fatalf("got %d archive entries, want 4", count)
	}
}


func TestArchiveIncludesFourBackendsAndAdmin(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	adminDir := filepath.Join(root, "admin")
	for _, dir := range []string{binDir, adminDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	binaries := []string{"config-center", "sdk-core", "sdk-service", "sdk-admin"}
	for _, name := range binaries {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(adminDir, "index.html"), []byte("frontend"), 0o644); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(t.TempDir(), "combined.tar.gz")
	if err := writeArchive(root, archivePath); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()

	expected := map[string]bool{
		"bin/": true,
		"admin/": true,
		"admin/index.html": true,
	}
	for _, name := range binaries {
		expected["bin/"+name] = true
	}
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !expected[header.Name] {
			t.Fatalf("unexpected archive entry: %s", header.Name)
		}
		delete(expected, header.Name)
		if filepath.Base(header.Name) != "" && header.Typeflag == tar.TypeReg &&
			len(header.Name) > len("bin/") && header.Name[:len("bin/")] == "bin/" &&
			header.Mode != 0o755 {
			t.Fatalf("%s: mode = %#o, want 0755", header.Name, header.Mode)
		}
	}
	if len(expected) != 0 {
		t.Fatalf("missing archive entries: %v", expected)
	}
}

func TestArchiveIncludesAnalyticsWebAndClickhouse(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"bin", "admin", "analytics-web", "clickhouse"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "analytics-web", "index.html"), []byte("analytics"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "clickhouse", "migrate.sql"), []byte("SELECT 1;"), 0o644); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(t.TempDir(), "analytics-web.tar.gz")
	if err := writeArchive(root, archivePath); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()

	got := map[string]bool{}
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[header.Name] = true
	}
	for _, want := range []string{"analytics-web/", "analytics-web/index.html", "clickhouse/", "clickhouse/migrate.sql"} {
		if !got[want] {
			t.Fatalf("missing archive entry %s (got=%v)", want, got)
		}
	}
}
