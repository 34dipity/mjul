//go:build e2e

package schema_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/P4suta/mjul/internal/cli"
)

func TestSavedCampaignReportsValidateAgainstAllThreeSchemas(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, source := range map[string]string{
		"go.mod":       "module example.org/sample\ngo 1.26\n",
		"sign.go":      "package sample\nfunc Sign(n int) bool { return n > 0 }\n",
		"sign_test.go": "package sample\nimport \"testing\"\nfunc TestSign(t *testing.T) { if !Sign(2) { t.Fatal(2) } }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var output, diagnostics bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run", "--format", "native,stryker,sarif"}, &output, &diagnostics); code != 0 {
		t.Fatalf("mjul run exited %d: %s", code, diagnostics.String())
	}
	for filename, schema := range map[string]string{"report.json": "report.json", "stryker.json": "upstream/stryker.json", "report.sarif": "upstream/sarif.json"} {
		t.Run(filename, func(t *testing.T) {
			validator, err := jsonschema.NewCompiler().Compile(schema)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "mjul-report", filename))
			if err != nil {
				t.Fatal(err)
			}
			value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := validator.Validate(value); err != nil {
				t.Fatal(err)
			}
		})
	}
}
