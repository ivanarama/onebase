package cli

import (
	"encoding/json"
	"regexp"

	"os"
	"path/filepath"
	"testing"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestSchemaSemanticNavigation(t *testing.T) {
	for _, kind := range []string{"subsystem", "home-page"} {
		t.Run(kind, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().Bool("list", false, "")
			cmd.Flags().String("kind", kind, "")
			out, err := captureStdout(t, func() error { return runSchema(cmd, nil) })
			if err != nil {
				t.Fatal(err)
			}
			var schema map[string]any
			if err := json.Unmarshal([]byte(out), &schema); err != nil {
				t.Fatal(err)
			}
			props := schema["properties"].(map[string]any)
			menu := props["menu"].(map[string]any)
			sections := menu["properties"].(map[string]any)["sections"].(map[string]any)
			section := sections["items"].(map[string]any)["properties"].(map[string]any)
			group := section["groups"].(map[string]any)["items"].(map[string]any)
			if group["additionalProperties"] != false {
				t.Fatal("groups must reject unknown nesting")
			}
			item := section["items"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
			pattern := regexp.MustCompile(item["target"].(map[string]any)["pattern"].(string))
			for _, v := range []string{"catalog:Classes", "register:Attendance:movements", "system:constants", "document:Приказ"} {
				if !pattern.MatchString(v) {
					t.Errorf("schema rejects %s", v)
				}
			}
			for _, v := range []string{"catalog:Class List", "register:X:other", "https://example.com", "catalog:X/Y", "catalog:X?foo=bar"} {
				if pattern.MatchString(v) {
					t.Errorf("schema accepts %s", v)
				}
			}
		})
	}
}

func TestSchemaHomePageMessages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home_page.yaml")
	require.NoError(t, os.WriteFile(path, []byte("messages: popup\nmessage_seconds: 10\n"), 0600))
	hp, err := metadata.LoadHomePage(path)
	require.NoError(t, err)
	out, err := captureStdout(t, func() error {
		_, err := executeRootArgs(t, "schema", "home-page")
		return err
	})
	require.NoError(t, err)
	var home map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &home))
	require.Equal(t, false, home["additionalProperties"])
	modes := schemaAt(t, home, "properties", "messages")
	require.Equal(t, "string", modes["type"])
	require.ElementsMatch(t, []any{"", "panel", hp.Messages}, modes["enum"])
	seconds := schemaAt(t, home, "properties", "message_seconds")
	require.Equal(t, "integer", seconds["type"])
	require.Equal(t, float64(0), seconds["minimum"])
	require.Equal(t, float64(300), seconds["maximum"])
	require.Equal(t, float64(metadata.DefaultMessageSeconds), seconds["default"])
	doc := publishedSchema(t)
	require.Equal(t, home, schemaAt(t, doc, "$defs", "home-page"))
	nested := schemaAt(t, doc, "$defs", "subsystem", "properties", "home_page")
	require.Equal(t, false, nested["additionalProperties"])
	for _, key := range []string{"messages", "message_seconds"} {
		require.NotContains(t, nested["properties"], key)
	}
}
