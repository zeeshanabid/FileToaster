package pathref

import (
	"encoding/json"
	"testing"
)

func TestUnmarshalBareStringIsLocal(t *testing.T) {
	var p PathRef
	if err := json.Unmarshal([]byte(`"/data/docs"`), &p); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if p.Type != TypeLocal || p.Path != "/data/docs" || p.Root != "" {
		t.Errorf("p = %+v", p)
	}
	if p.IsS3() {
		t.Error("bare string must not be S3")
	}
}

func TestUnmarshalObject(t *testing.T) {
	var p PathRef
	if err := json.Unmarshal([]byte(`{"type":"s3","root":"mybucket","path":"dir/file.txt"}`), &p); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !p.IsS3() || p.Root != "mybucket" || p.Path != "dir/file.txt" {
		t.Errorf("p = %+v", p)
	}
}

func TestUnmarshalObjectDefaultsToLocal(t *testing.T) {
	var p PathRef
	if err := json.Unmarshal([]byte(`{"path":"/data/docs"}`), &p); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if p.Type != TypeLocal || p.IsS3() {
		t.Errorf("p = %+v, want normalized local type", p)
	}
}

func TestVirtual(t *testing.T) {
	p := PathRef{Type: TypeS3, Root: "b", Path: "dir/file.txt"}
	if got := p.Virtual(); got != "/__s3__/b/dir/file.txt" {
		t.Errorf("Virtual = %q", got)
	}
	root := PathRef{Type: TypeS3, Root: "b", Path: ""}
	if got := root.Virtual(); got != "/__s3__/b" {
		t.Errorf("root Virtual = %q", got)
	}
}

func TestSplitVirtual(t *testing.T) {
	root, rel, ok := SplitVirtual("/__s3__/b/dir/file.txt")
	if !ok || root != "b" || rel != "dir/file.txt" {
		t.Errorf("SplitVirtual = (%q, %q, %v)", root, rel, ok)
	}
	root, rel, ok = SplitVirtual("/__s3__/b")
	if !ok || root != "b" || rel != "" {
		t.Errorf("SplitVirtual(root) = (%q, %q, %v)", root, rel, ok)
	}
	if _, _, ok := SplitVirtual("/data/docs"); ok {
		t.Error("local path must not split as virtual")
	}
}

func TestValid(t *testing.T) {
	cases := []struct {
		name string
		ref  PathRef
		want bool
	}{
		{"local with path", PathRef{Type: TypeLocal, Path: "/data/docs"}, true},
		{"local empty path", PathRef{Type: TypeLocal, Path: ""}, false},
		{"local whitespace path", PathRef{Type: TypeLocal, Path: "  "}, false},
		{"s3 with key", PathRef{Type: TypeS3, Root: "b", Path: "dir/a.txt"}, true},
		{"s3 root itself", PathRef{Type: TypeS3, Root: "b", Path: ""}, true},
		{"s3 missing root", PathRef{Type: TypeS3, Path: "dir/a.txt"}, false},
		{"s3 empty root", PathRef{Type: TypeS3, Root: "  ", Path: "a.txt"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ref.Valid(); got != tc.want {
				t.Errorf("Valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	p := PathRef{Type: TypeS3, Root: "b", Path: "a/b.txt"}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var back PathRef
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if back != p {
		t.Errorf("round trip = %+v, want %+v", back, p)
	}
}
