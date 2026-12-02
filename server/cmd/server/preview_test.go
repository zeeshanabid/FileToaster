// Package main provides tests for the preview extension functions.
package main

import (
	"testing"
)

func TestPreviewTextExtensions(t *testing.T) {
	exts := PreviewTextExtensions()
	if len(exts) == 0 {
		t.Fatal("expected non-empty text extensions list")
	}

	// Check some expected extensions are present
	expected := []string{"txt", "md", "json", "yaml", "go", "py", "rs", "js", "ts", "html", "css"}
	for _, exp := range expected {
		found := false
		for _, ext := range exts {
			if ext == exp {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected extension %q not found in text extensions", exp)
		}
	}

	// Ensure no extensions have leading dots
	for _, ext := range exts {
		if len(ext) > 0 && ext[0] == '.' {
			t.Errorf("extension %q should not have leading dot", ext)
		}
	}

	// Ensure all lowercase
	for _, ext := range exts {
		for _, r := range ext {
			if r >= 'A' && r <= 'Z' {
				t.Errorf("extension %q should be lowercase", ext)
				break
			}
		}
	}
}

func TestPreviewImageExtensions(t *testing.T) {
	exts := PreviewImageExtensions()
	if len(exts) == 0 {
		t.Fatal("expected non-empty image extensions list")
	}

	// Check some expected extensions are present
	expected := []string{"jpg", "png", "gif", "webp", "svg", "bmp"}
	for _, exp := range expected {
		found := false
		for _, ext := range exts {
			if ext == exp {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected extension %q not found in image extensions", exp)
		}
	}

	// Ensure no extensions have leading dots
	for _, ext := range exts {
		if len(ext) > 0 && ext[0] == '.' {
			t.Errorf("extension %q should not have leading dot", ext)
		}
	}

	// Ensure all lowercase
	for _, ext := range exts {
		for _, r := range ext {
			if r >= 'A' && r <= 'Z' {
				t.Errorf("extension %q should be lowercase", ext)
				break
			}
		}
	}
}

func TestIsPreviewableFile(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected bool
	}{
		// Text files
		{"txt file", "test.txt", true},
		{"md file", "readme.md", true},
		{"json file", "config.json", true},
		{"yaml file", "config.yaml", true},
		{"yml file", "config.yml", true},
		{"go file", "main.go", true},
		{"py file", "script.py", true},
		{"rs file", "main.rs", true},
		{"js file", "app.js", true},
		{"ts file", "app.ts", true},
		{"html file", "index.html", true},
		{"css file", "style.css", true},
		{"sh file", "script.sh", true},
		{"gitignore", "test.gitignore", true},
		{"env file", "test.env", true},
		{"eslintrc", "test.eslintrc", true},
		{"prettierrc", "test.prettierrc", true},
		{"babelrc", "test.babelrc", true},
		{"stylelintrc", "test.stylelintrc", true},

		// Image files
		{"jpg file", "image.jpg", true},
		{"jpeg file", "image.jpeg", true},
		{"png file", "image.png", true},
		{"gif file", "image.gif", true},
		{"webp file", "image.webp", true},
		{"svg file", "image.svg", true},
		{"bmp file", "image.bmp", true},
		{"tiff file", "image.tiff", true},
		{"heic file", "image.heic", true},
		{"avif file", "image.avif", true},
		{"jxl file", "image.jxl", true},

		// Non-previewable files
		{"exe file", "app.exe", false},
		{"bin file", "data.bin", false},
		{"pdf file", "doc.pdf", false},
		{"zip file", "archive.zip", false},
		{"tar file", "archive.tar", false},
		{"gz file", "archive.gz", false},
		{"no extension", "README", false},
		{"empty path", "", false},
		{"directory", "path/to/dir", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isPreviewableFile(tt.path)
			if result != tt.expected {
				t.Errorf("isPreviewableFile(%q) = %v, want %v", tt.path, result, tt.expected)
			}
		})
	}
}

func TestMimeTypeForPath(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected string
	}{
		{"jpg", "image.jpg", "image/jpeg"},
		{"jpeg", "image.jpeg", "image/jpeg"},
		{"png", "image.png", "image/png"},
		{"gif", "image.gif", "image/gif"},
		{"webp", "image.webp", "image/webp"},
		{"bmp", "image.bmp", "image/bmp"},
		{"svg", "image.svg", "image/svg+xml"},
		{"tiff", "image.tiff", "image/tiff"},
		{"ico", "favicon.ico", "image/x-icon"},
		{"txt", "file.txt", "text/plain; charset=utf-8"},
		{"md", "readme.md", "text/plain; charset=utf-8"},
		{"json", "config.json", "application/json; charset=utf-8"},
		{"yaml", "config.yaml", "application/yaml; charset=utf-8"},
		{"xml", "config.xml", "application/xml; charset=utf-8"},
		{"csv", "data.csv", "text/csv; charset=utf-8"},
		{"html", "index.html", "text/html; charset=utf-8"},
		{"css", "style.css", "text/css; charset=utf-8"},
		{"js", "app.js", "text/javascript; charset=utf-8"},
		{"ts", "app.ts", "text/x-typescript; charset=utf-8"},
		{"py", "script.py", "text/x-python; charset=utf-8"},
		{"rs", "main.rs", "text/x-rust; charset=utf-8"},
		{"go", "main.go", "text/x-go; charset=utf-8"},
		{"java", "Main.java", "text/x-java; charset=utf-8"},
		{"c", "main.c", "text/x-c; charset=utf-8"},
		{"cpp", "main.cpp", "text/x-c++; charset=utf-8"},
		{"sh", "script.sh", "application/x-sh; charset=utf-8"},
		{"toml", "config.toml", "application/toml; charset=utf-8"},
		{"ini", "config.ini", "text/plain; charset=utf-8"},
		{"sql", "query.sql", "application/sql; charset=utf-8"},
		{"php", "index.php", "application/x-httpd-php; charset=utf-8"},
		{"rb", "script.rb", "text/x-ruby; charset=utf-8"},
		{"pl", "script.pl", "text/x-perl; charset=utf-8"},
		{"lua", "script.lua", "text/x-lua; charset=utf-8"},
		{"vim", "config.vim", "text/x-vim; charset=utf-8"},
		{"gitignore", "test.gitignore", "text/plain; charset=utf-8"},
		{"env", "test.env", "text/plain; charset=utf-8"},
		{"eslintrc", "test.eslintrc", "application/json; charset=utf-8"},
		{"unknown", "file.xyz", "application/octet-stream"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mimeTypeForPath(tt.path)
			if result != tt.expected {
				t.Errorf("mimeTypeForPath(%q) = %q, want %q", tt.path, result, tt.expected)
			}
		})
	}
}
