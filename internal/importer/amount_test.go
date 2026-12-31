package importer_test

import (
	"fmt"
	"testing"

	"github.com/nreymundo/moneyrows/internal/importer"
)

func FuzzAmount(f *testing.F) {
	for raw, want := range map[string]int64{
		".01": 1, " 0002,5 ": 250, "9999999.99": 999999999, "1": 100,
		"10000000": 0, "0": 0, "-1": 0, "1.": 0, "0.001": 0, "1,002.00": 0, "1e2": 0,
	} {
		if got, ok := importer.Amount(raw); got != want || ok != (want > 0) {
			f.Fatalf("%q = %d, %t", raw, got, ok)
		}
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		cents, ok := importer.Amount(raw)
		if ok {
			canonical := fmt.Sprintf("%d.%02d", cents/100, cents%100)
			if n, valid := importer.Amount(canonical); !valid || n != cents || n < 1 || n > 999999999 {
				t.Fatal(canonical)
			}
		}
	})
}
