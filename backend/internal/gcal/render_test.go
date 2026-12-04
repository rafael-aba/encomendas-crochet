package gcal

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// go test ./internal/gcal -update rewrites the golden files after an
// intended change; review the diff before keeping it.
var update = flag.Bool("update", false, "rewrite golden files")

// Fixed ids so the golden files stay stable.
var (
	fullID, _    = bson.ObjectIDFromHex("6750a1c2e4b0f1a2b3c4d5e6")
	minimalID, _ = bson.ObjectIDFromHex("6750a1c2e4b0f1a2b3c4d5e7")
)

func strPtr(s string) *string { return &s }

func fullOrder() store.Order {
	return store.Order{
		ID:            fullID,
		ClientName:    "Maria Silva",
		ClientContact: "(11) 98765-4321",
		Piece:         "Amigurumi urso, 25 cm",
		RecipeURL:     "https://example.com/receitas/urso",
		PriceCents:    120000,
		DepositCents:  60000,
		DepositPaid:   true,
		Status:        "in_progress",
		StartDate:     strPtr("2026-12-02"),
		DueDate:       "2026-12-15",
		Notes:         "entregar com laço azul",
	}
}

func TestRenderEventGolden(t *testing.T) {
	cases := map[string]func() store.Order{
		"full": fullOrder,
		"no_start_date": func() store.Order {
			o := fullOrder()
			o.StartDate = nil
			return o
		},
		"delivered": func() store.Order {
			o := fullOrder()
			o.Status = "delivered"
			return o
		},
		"minimal": func() store.Order {
			// Only the required fields; deposit pending isn't mentioned
			// when there's no deposit.
			return store.Order{ID: minimalID, ClientName: "Ana", Piece: "Touca", Status: "waiting", DueDate: "2026-12-31"}
		},
	}
	for name, order := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := json.MarshalIndent(RenderEvent(order(), "http://localhost:8080"), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", name+".golden.json")
			if *update {
				os.MkdirAll("testdata", 0o755)
				if err := os.WriteFile(path, append(got, '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if string(append(got, '\n')) != string(want) {
				t.Errorf("event differs from %s:\n got: %s\nwant: %s", path, got, want)
			}
		})
	}
}

func TestFormatMoney(t *testing.T) {
	for cents, want := range map[int64]string{
		0:         "R$ 0,00",
		5:         "R$ 0,05",
		12000:     "R$ 120,00",
		120050:    "R$ 1.200,50",
		100000000: "R$ 1.000.000,00",
	} {
		if got := FormatMoney(cents); got != want {
			t.Errorf("FormatMoney(%d) = %q, want %q", cents, got, want)
		}
	}
}

func TestDatesAcrossMonthAndYear(t *testing.T) {
	if got := addDay("2026-12-31"); got != "2027-01-01" {
		t.Errorf("addDay = %s", got)
	}
	if got := FormatDate("2026-02-03"); got != "03/02/2026" {
		t.Errorf("FormatDate = %s", got)
	}
}
