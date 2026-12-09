package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// s3ValidYAML returns a valid config with one S3 root using literal keys.
func s3ValidYAML(t *testing.T) string {
	t.Helper()
	return "session_secret: x\n" +
		"admin_user: testuser\n" +
		"allowed_paths:\n  - name: Files\n    path: " + t.TempDir() + "\n" +
		"tmp_dir: " + secureTmpDir(t) + "\n" +
		"s3_compatible_roots:\n" +
		"  - name: Bucket\n" +
		"    bucket: my-bucket\n" +
		"    access_key: AKIAXXXXXXXXXXXXXXXX\n" +
		"    secret_key: supersecret\n"
}

func TestValidateS3RootValid(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Addr = ":8080"
	cfg.AdminUser = "testuser"
	cfg.AllowedPaths = allowedOne(t.TempDir())
	cfg.SessionSecret = "x"
	cfg.TMPDir = t.TempDir()
	cfg.S3CompatibleRoots = []S3CompatibleRoot{{
		Name:      "Bucket",
		Bucket:    "my-bucket",
		AccessKey: "AKIAXXXXXXXXXXXXXXXX",
		SecretKey: "supersecret",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate = %v, want nil", err)
	}
}

func TestValidateS3RootErrors(t *testing.T) {
	cases := map[string]struct {
		root     S3CompatibleRoot
		errMatch string
	}{
		"missing name": {
			root:     S3CompatibleRoot{Bucket: "b", AccessKey: "a", SecretKey: "s"},
			errMatch: "name is required",
		},
		"missing bucket": {
			root:     S3CompatibleRoot{Name: "n", AccessKey: "a", SecretKey: "s"},
			errMatch: "bucket is required",
		},
		"neither access key source": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", SecretKey: "s"},
			errMatch: "must set one of access_key or access_key_var",
		},
		"both access key sources": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", AccessKey: "a", AccessKeyVar: "V", SecretKey: "s"},
			errMatch: "mutually exclusive",
		},
		"neither secret key source": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", AccessKey: "a"},
			errMatch: "must set one of secret_key or secret_key_var",
		},
		"both secret key sources": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", AccessKey: "a", SecretKey: "s", SecretKeyVar: "V"},
			errMatch: "mutually exclusive",
		},
		"missing env var": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", AccessKeyVar: "FILETOASTER_TEST_MISSING_KEY", SecretKey: "s"},
			errMatch: "not set or is empty",
		},
		"empty env var": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", AccessKey: "a", SecretKeyVar: "FILETOASTER_TEST_EMPTY_KEY"},
			errMatch: "not set or is empty",
		},
		"bad endpoint scheme": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", Endpoint: "ftp://example.com", AccessKey: "a", SecretKey: "s"},
			errMatch: "must use the http or https scheme",
		},
		"bad endpoint url": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", Endpoint: "http://[::1", AccessKey: "a", SecretKey: "s"},
			errMatch: "not a valid URL",
		},
		"prefix with traversal": {
			root:     S3CompatibleRoot{Name: "n", Bucket: "b", Prefix: "../escape", AccessKey: "a", SecretKey: "s"},
			errMatch: `must not contain ".."`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			errs := validateS3Root(tc.root, 0)
			if len(errs) == 0 {
				t.Fatalf("validateS3Root = no errors, want error matching %q", tc.errMatch)
			}
			joined := strings.Join(errs, "; ")
			if !strings.Contains(joined, tc.errMatch) {
				t.Errorf("errors = %q, want it to contain %q", joined, tc.errMatch)
			}
		})
	}
}

func TestValidateS3RootValidEndpointAndPrefix(t *testing.T) {
	errs := validateS3Root(S3CompatibleRoot{
		Name:      "n",
		Bucket:    "b",
		Endpoint:  "http://minio:9000",
		Prefix:    "/production/backups/",
		AccessKey: "a",
		SecretKey: "s",
	}, 0)
	if len(errs) != 0 {
		t.Errorf("validateS3Root = %v, want nil", errs)
	}
}

func TestValidateS3RootNameUniqueAcrossTypes(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Addr = ":8080"
	cfg.AdminUser = "testuser"
	cfg.AllowedPaths = []AllowedPath{{Name: "Dup", Path: t.TempDir()}}
	cfg.SessionSecret = "x"
	cfg.TMPDir = t.TempDir()
	cfg.S3CompatibleRoots = []S3CompatibleRoot{{
		Name: "Dup", Bucket: "b", AccessKey: "a", SecretKey: "s",
	}}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate = nil, want duplicate-name error")
	}
	if !strings.Contains(err.Error(), "used more than once") {
		t.Errorf("error = %q, want duplicate-name message", err.Error())
	}
}

func TestResolveS3Roots(t *testing.T) {
	t.Setenv("FILETOASTER_TEST_S3_KEY", "env-access-key")
	t.Setenv("FILETOASTER_TEST_S3_SECRET", "env-secret-key")
	cfg := DefaultConfig()
	cfg.S3CompatibleRoots = []S3CompatibleRoot{
		{
			Name:         "env-root",
			Bucket:       "b",
			AccessKeyVar: "FILETOASTER_TEST_S3_KEY",
			SecretKeyVar: "FILETOASTER_TEST_S3_SECRET",
			Prefix:       "/production/",
		},
		{
			Name:      "literal-root",
			Bucket:    "b2",
			AccessKey: "literal-key",
			SecretKey: "literal-secret",
		},
	}
	cfg.resolveS3Roots()

	envRoot := cfg.S3CompatibleRoots[0]
	if envRoot.AccessKey != "env-access-key" || envRoot.SecretKey != "env-secret-key" {
		t.Errorf("env vars not resolved: %+v", envRoot)
	}
	if envRoot.AccessKeyVar != "" || envRoot.SecretKeyVar != "" {
		t.Errorf("*Var fields should be cleared: %+v", envRoot)
	}
	if envRoot.Prefix != "production" {
		t.Errorf("Prefix = %q, want %q (trimmed slashes)", envRoot.Prefix, "production")
	}
	litRoot := cfg.S3CompatibleRoots[1]
	if litRoot.AccessKey != "literal-key" || litRoot.SecretKey != "literal-secret" {
		t.Errorf("literal keys changed: %+v", litRoot)
	}
}

func TestLoadS3RootsWithEnvVar(t *testing.T) {
	t.Setenv("FILETOASTER_TEST_S3_KEY", "env-access-key")
	t.Setenv("FILETOASTER_TEST_S3_SECRET", "env-secret-key")
	yaml := "session_secret: x\nadmin_user: testuser\n" +
		"allowed_paths:\n  - name: Files\n    path: " + t.TempDir() + "\n" +
		"tmp_dir: " + secureTmpDir(t) + "\n" +
		"s3_compatible_roots:\n" +
		"  - name: EnvBucket\n" +
		"    bucket: my-bucket\n" +
		"    endpoint: http://minio:9000\n" +
		"    region: us-east-1\n" +
		"    access_key_var: FILETOASTER_TEST_S3_KEY\n" +
		"    secret_key_var: FILETOASTER_TEST_S3_SECRET\n" +
		"    prefix: production/\n"
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if len(cfg.S3CompatibleRoots) != 1 {
		t.Fatalf("S3CompatibleRoots = %v, want 1 entry", cfg.S3CompatibleRoots)
	}
	root := cfg.S3CompatibleRoots[0]
	if root.Name != "EnvBucket" || root.Bucket != "my-bucket" || root.Endpoint != "http://minio:9000" || root.Region != "us-east-1" {
		t.Errorf("root fields = %+v", root)
	}
	if root.AccessKey != "env-access-key" || root.SecretKey != "env-secret-key" {
		t.Errorf("credentials not resolved from env vars: %+v", root)
	}
	if root.AccessKeyVar != "" || root.SecretKeyVar != "" {
		t.Errorf("*Var fields should be cleared after Load: %+v", root)
	}
	if root.Prefix != "production" {
		t.Errorf("Prefix = %q, want %q", root.Prefix, "production")
	}
}

func TestLoadS3RootsMissingEnvVarFails(t *testing.T) {
	yaml := "session_secret: x\nadmin_user: testuser\n" +
		"allowed_paths:\n  - name: Files\n    path: " + t.TempDir() + "\n" +
		"tmp_dir: " + secureTmpDir(t) + "\n" +
		"s3_compatible_roots:\n" +
		"  - name: Broken\n" +
		"    bucket: my-bucket\n" +
		"    access_key_var: FILETOASTER_TEST_DEFINITELY_NOT_SET\n" +
		"    secret_key: s\n"
	_, err := Load(writeConfig(t, yaml))
	if err == nil {
		t.Fatal("Load = nil, want error for missing env var reference")
	}
	if !strings.Contains(err.Error(), "FILETOASTER_TEST_DEFINITELY_NOT_SET") {
		t.Errorf("error = %q, want it to name the missing env var", err.Error())
	}
}

func TestLoadForEditKeepsS3VarFields(t *testing.T) {
	yaml := "session_secret: x\n" +
		"admin_user: testuser\n" +
		"allowed_paths:\n  - name: Files\n    path: " + t.TempDir() + "\n" +
		"tmp_dir: " + secureTmpDir(t) + "\n" +
		"s3_compatible_roots:\n" +
		"  - name: VarRoot\n" +
		"    bucket: b\n" +
		"    access_key_var: SOME_KEY_VAR\n" +
		"    secret_key_var: SOME_SECRET_VAR\n"
	path := writeConfig(t, yaml)
	// LoadForEdit validates without env overrides, so the var fields must be
	// accepted as-is and kept for round-tripping back to disk.
	t.Setenv("SOME_KEY_VAR", "k")
	t.Setenv("SOME_SECRET_VAR", "s")
	cfg, err := LoadForEdit(path)
	if err != nil {
		t.Fatalf("LoadForEdit = %v", err)
	}
	var found *S3CompatibleRoot
	for i := range cfg.S3CompatibleRoots {
		if cfg.S3CompatibleRoots[i].Name == "VarRoot" {
			found = &cfg.S3CompatibleRoots[i]
		}
	}
	if found == nil {
		t.Fatal("VarRoot entry not found")
	}
	if found.AccessKeyVar != "SOME_KEY_VAR" || found.SecretKeyVar != "SOME_SECRET_VAR" {
		t.Errorf("LoadForEdit must not resolve or clear *Var fields: %+v", found)
	}
}

func TestS3RootsEnvOverride(t *testing.T) {
	t.Setenv("FILETOASTER_S3_ROOTS", "- name: EnvOverrideBucket\n  bucket: override-bucket\n  access_key: a\n  secret_key: s\n")
	yaml := s3ValidYAML(t)
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if len(cfg.S3CompatibleRoots) != 1 || cfg.S3CompatibleRoots[0].Name != "EnvOverrideBucket" || cfg.S3CompatibleRoots[0].Bucket != "override-bucket" {
		t.Errorf("S3CompatibleRoots override = %+v", cfg.S3CompatibleRoots)
	}
}

func TestS3RootsEnvOverrideMalformedIgnored(t *testing.T) {
	t.Setenv("FILETOASTER_S3_ROOTS", "- name: [unclosed")
	cfg, err := Load(writeConfig(t, s3ValidYAML(t)))
	if err != nil {
		t.Fatalf("Load = %v, want malformed env override ignored", err)
	}
	if len(cfg.S3CompatibleRoots) != 1 || cfg.S3CompatibleRoots[0].Name != "Bucket" {
		t.Errorf("file roots should survive malformed env override: %+v", cfg.S3CompatibleRoots)
	}
}

func TestS3RootsSaveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved.yaml")
	cfg := DefaultConfig()
	cfg.Addr = ":8080"
	cfg.AdminUser = "testuser"
	cfg.AllowedPaths = allowedOne(t.TempDir())
	cfg.SessionSecret = "roundtrip"
	cfg.TMPDir = secureTmpDir(t)
	cfg.S3CompatibleRoots = []S3CompatibleRoot{{
		Name:      "Bucket",
		Bucket:    "my-bucket",
		Endpoint:  "http://minio:9000",
		AccessKey: "a",
		SecretKey: "s",
		Prefix:    "prod",
	}}
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	// Saved YAML must use 2-space indentation for the S3 section.
	if !strings.Contains(string(data), "s3_compatible_roots:\n  - name: Bucket\n") {
		t.Errorf("saved config missing 2-space-indented s3_compatible_roots:\n%s", data)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload Load = %v", err)
	}
	if len(reloaded.S3CompatibleRoots) != 1 {
		t.Fatalf("roundtrip S3CompatibleRoots = %v, want 1 entry", reloaded.S3CompatibleRoots)
	}
	got := reloaded.S3CompatibleRoots[0]
	if got.Name != "Bucket" || got.Bucket != "my-bucket" || got.Endpoint != "http://minio:9000" || got.AccessKey != "a" || got.SecretKey != "s" || got.Prefix != "prod" {
		t.Errorf("roundtrip root = %+v", got)
	}
}

func TestDefaultConfigTemplateIncludesS3Section(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FILETOASTER_TMP_DIR", secureTmpDir(t))
	path := filepath.Join(home, ".filetoaster", "config.yaml")
	if _, err := WriteDefaultConfig(path); err != nil {
		t.Fatalf("WriteDefaultConfig: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read default config: %v", err)
	}
	content := string(data)
	// The auto-created config uses 2-space indentation for allowed_paths.
	if !strings.Contains(content, "allowed_paths:\n  - name: Home\n") {
		t.Errorf("default config missing 2-space-indented allowed_paths:\n%s", content)
	}
	// And documents the S3 roots section (commented out by default).
	if !strings.Contains(content, "s3_compatible_roots:") {
		t.Errorf("default config should document s3_compatible_roots:\n%s", content)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load(auto-created) = %v", err)
	}
	if len(cfg.S3CompatibleRoots) != 0 {
		t.Errorf("auto-created config should have no active S3 roots: %+v", cfg.S3CompatibleRoots)
	}
}
