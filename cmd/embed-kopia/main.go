package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const version = "0.23.1"

type target struct {
	archive       string
	archiveSHA256 string
	binarySHA256  string
}

var targets = map[string]target{
	"linux-amd64":  {archive: "kopia-0.23.1-linux-x64.tar.gz", archiveSHA256: "416d0f84a3dbb321a8b2d8f0997b1a0a6e915babe79ee76fa6e4d2bd1e1c5178", binarySHA256: "e306c3d48b47756912928738241baffe68d1a8a16ab804ab3fbabd725a61df7f"},
	"linux-arm64":  {archive: "kopia-0.23.1-linux-arm64.tar.gz", archiveSHA256: "a4ffbc019e0b0f932e2632054e73ec521dc1e80172a00095369c53ecf4e5a6cb", binarySHA256: "7986754bdc38d8bbb1d03368c22f7a499171f3f0bec86b834a8153fb1b58ab06"},
	"darwin-amd64": {archive: "kopia-0.23.1-macOS-x64.tar.gz", archiveSHA256: "89dd7160a1266413c73bd0aa92459c5e739fcaed2ba30a4cca30aef179f11042", binarySHA256: "a08fc573fe244d06a3f11dccf2e95f2837fbc1a80fa708197bb6b1a90c7b1ba9"},
	"darwin-arm64": {archive: "kopia-0.23.1-macOS-arm64.tar.gz", archiveSHA256: "19e6ed637221f4dfd46a46e978ec4c509c386b522d746db2cd6762b217478111", binarySHA256: "2b73694b6cfc3bd064e4db744aa9e9674dc804997a67405351f43c95a9d274fa"},
}

func main() {
	output := flag.String("out", "internal/kopia/assets", "directory for compressed Kopia binaries")
	flag.Parse()
	if err := generate(*output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(output string) error {
	if err := os.MkdirAll(output, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	for name, item := range targets {
		archive, err := download(client, "https://github.com/kopia/kopia/releases/download/v"+version+"/"+item.archive)
		if err != nil {
			return err
		}
		if hash(archive) != item.archiveSHA256 {
			return fmt.Errorf("kopia release archive checksum mismatch for %s", item.archive)
		}
		binary, err := extractBinary(archive)
		if err != nil {
			return fmt.Errorf("extract Kopia for %s: %w", name, err)
		}
		if hash(binary) != item.binarySHA256 {
			return fmt.Errorf("kopia executable checksum mismatch for %s", name)
		}
		filename := filepath.Join(output, "kopia-"+version+"-"+name+".gz")
		if err := writeGzip(filename, binary); err != nil {
			return err
		}
		fmt.Printf("embedded %s (%d bytes)\n", name, len(binary))
	}
	return nil
}

func download(client *http.Client, url string) ([]byte, error) {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create Kopia download request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("download pinned Kopia release: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download pinned Kopia release: HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 100<<20))
}

func extractBinary(archive []byte) ([]byte, error) {
	compressed, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = compressed.Close() }()
	reader := tar.NewReader(compressed)
	var binary []byte
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(header.Name) != "kopia" || header.Typeflag != tar.TypeReg {
			continue
		}
		if binary != nil {
			return nil, errors.New("multiple Kopia executables in release archive")
		}
		binary, err = io.ReadAll(io.LimitReader(reader, 100<<20))
		if err != nil {
			return nil, err
		}
	}
	if len(binary) == 0 {
		return nil, errors.New("kopia executable not found in release archive")
	}
	return binary, nil
}

func writeGzip(path string, data []byte) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create embedded Kopia asset: %w", err)
	}
	writer, err := gzip.NewWriterLevel(file, gzip.BestCompression)
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("compress embedded Kopia asset: %w", err)
	}
	writer.ModTime = time.Time{}
	if _, err := writer.Write(data); err != nil {
		_ = writer.Close()
		_ = file.Close()
		return fmt.Errorf("write embedded Kopia asset: %w", err)
	}
	if err := writer.Close(); err != nil {
		_ = file.Close()
		return fmt.Errorf("finish embedded Kopia asset: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close embedded Kopia asset: %w", err)
	}
	return nil
}

func hash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
