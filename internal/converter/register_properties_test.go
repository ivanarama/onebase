package converter_test

import (
	"fmt"
	"github.com/ivantit66/onebase/internal/converter"
	"github.com/ivantit66/onebase/internal/metadata"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConvertRegisterProperties(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			src := t.TempDir()
			out := filepath.Join(t.TempDir(), "result")
			write := func(kind, name, prop, value string) {
				t.Helper()
				properties := fmt.Sprintf("<Properties><Name>%s</Name><%s>%s</%s></Properties>", name, prop, value, prop)
				dir := filepath.Join(src, kind+"s")
				if legacy {
					dir = filepath.Join(dir, name, "Ext")
					if err := os.MkdirAll(dir, 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "Metadata.xml"), []byte(properties), 0644); err != nil {
						t.Fatal(err)
					}
				} else {
					writeV83(t, dir, name, "<MetaDataObject><"+kind+">"+properties+"</"+kind+"></MetaDataObject>")
				}
			}
			for name, v := range map[string]string{"Sales": "Turnovers", "Stock": "Balance", "Future": "UnknownKind"} {
				write("AccumulationRegister", name, "RegisterType", v)
			}
			for name, v := range map[string]string{"Daily": "Day", "Today": "Nonperiodical", "Future": "UnknownPeriod"} {
				write("InformationRegister", name, "InformationRegisterPeriodicity", v)
			}
			_, err := converter.Convert(converter.Options{SourceDir: src, OutDir: out})
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]bool{"sales": true, "stock": false} {
				reg, err := metadata.LoadRegisterFile(filepath.Join(out, "registers", name+".yaml"))
				if err != nil {
					t.Fatal(err)
				}
				if reg.IsTurnover() != want {
					t.Errorf("%s: kind=%s", name, reg.Kind)
				}
			}
			for name, want := range map[string]bool{"daily": true, "today": false} {
				reg, err := metadata.LoadInfoRegisterFile(filepath.Join(out, "inforegs", name+".yaml"))
				if err != nil {
					t.Fatal(err)
				}
				if reg.Periodic != want {
					t.Errorf("%s: periodic=%t", name, reg.Periodic)
				}
			}
			report := readFile(t, filepath.Join(out, "conversion_report.txt"))
			for _, note := range []string{`Daily: InformationRegisterPeriodicity="Day"`, `Future: RegisterType="UnknownKind"`, `Future: InformationRegisterPeriodicity="UnknownPeriod"`} {
				if !strings.Contains(report, note) {
					t.Errorf("нет пояснения %q в отчёте: %s", note, report)
				}
			}
		})
	}
}
