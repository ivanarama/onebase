package configfmt

import (
	"bytes"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestFormatYAMLAnchorOrder(t *testing.T) {
	input := []byte(`permissions:
  documents:
    Invoice: &ops [read, write]
  catalogs:
    Buyer: *ops
name: Operator
`)
	out, err := FormatYAMLBytes(input)
	if err != nil {
		t.Fatal(err)
	}
	var role struct {
		Permissions map[string]map[string][]string
	}
	if err := yaml.Unmarshal(out, &role); err != nil {
		t.Fatalf("cannot reload: %v\n%s", err, out)
	}
	if !slices.Equal(role.Permissions["catalogs"]["Buyer"], []string{"read", "write"}) {
		t.Fatalf("alias changed: %s", out)
	}
	if !bytes.HasPrefix(out, []byte("name: Operator\n")) {
		t.Fatalf("independent keys not sorted: %s", out)
	}
	again, err := FormatYAMLBytes(out)
	if err != nil || !bytes.Equal(out, again) {
		t.Fatalf("second format: %v\n%s", err, again)
	}
}

func TestFormatYAMLRepeatedAnchor(t *testing.T) {
	out, err := FormatYAMLBytes([]byte("z: &item first\na: [*item]\nb: &item second\nc: [*item]\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ A, C []string }
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.A, []string{"first"}) || !slices.Equal(got.C, []string{"second"}) {
		t.Fatalf("alias target changed: %s", out)
	}
}
