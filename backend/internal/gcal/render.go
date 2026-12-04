package gcal

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/calendar/v3"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

var statusLabel = map[string]string{
	"waiting":     "Aguardando",
	"in_progress": "Em produção",
	"ready":       "Pronto",
	"delivered":   "Entregue",
	"cancelled":   "Cancelado",
}

// Google's fixed event colours; the app's status chips use the same ones.
var statusColor = map[string]string{
	"waiting":     "5",  // Banana
	"in_progress": "7",  // Peacock
	"ready":       "10", // Basil
	"delivered":   "8",  // Graphite
}

// RenderEvent builds the calendar event for an order. It's a pure function
// so its output can be checked with golden files. Cancelled orders have no
// event; the worker never calls this for them.
func RenderEvent(o store.Order, baseURL string) *calendar.Event {
	start := o.DueDate
	if o.StartDate != nil {
		start = *o.StartDate
	}

	summary := "🧶 " + o.ClientName + " — " + o.Piece
	if o.Status == "delivered" {
		summary = "✅ " + summary
	}

	return &calendar.Event{
		Summary:     summary,
		Description: describe(o, baseURL),
		// All-day events use Date, not DateTime. Google's end date is
		// exclusive, so an order due on the 15th ends on the 16th.
		Start:        &calendar.EventDateTime{Date: start},
		End:          &calendar.EventDateTime{Date: addDay(o.DueDate)},
		ColorId:      statusColor[o.Status],
		Transparency: "transparent", // orders don't make the user show as busy
		Reminders:    &calendar.EventReminders{UseDefault: false, ForceSendFields: []string{"UseDefault"}},
		ExtendedProperties: &calendar.EventExtendedProperties{
			Private: map[string]string{"orderId": o.ID.Hex()},
		},
	}
}

// describe writes every field of the order in pt-BR, leaving out empty ones.
func describe(o store.Order, baseURL string) string {
	var lines []string
	add := func(s string) { lines = append(lines, s) }

	client := "Cliente: " + o.ClientName
	if o.ClientContact != "" {
		client += " · " + o.ClientContact
	}
	add(client)
	add("Peça: " + o.Piece)
	if o.RecipeURL != "" {
		add("Receita: " + o.RecipeURL)
	}

	var money []string
	if o.PriceCents > 0 {
		money = append(money, "Valor: "+FormatMoney(o.PriceCents))
	}
	if o.DepositCents > 0 {
		paid := "pendente"
		if o.DepositPaid {
			paid = "pago"
		}
		money = append(money, fmt.Sprintf("Sinal: %s (%s)", FormatMoney(o.DepositCents), paid))
	} else if o.DepositPaid {
		money = append(money, "Sinal: pago")
	}
	if len(money) > 0 {
		add(strings.Join(money, " · "))
	}

	add("Status: " + statusLabel[o.Status])
	dates := "Entrega: " + FormatDate(o.DueDate)
	if o.StartDate != nil {
		dates = "Início: " + FormatDate(*o.StartDate) + " · " + dates
	}
	add(dates)
	if o.Notes != "" {
		add("Obs.: " + o.Notes)
	}

	add("")
	add(fmt.Sprintf("Abrir no app: %s/#/encomendas/%s", baseURL, o.ID.Hex()))
	return strings.Join(lines, "\n")
}

// FormatMoney writes centavos the Brazilian way: 120050 -> "R$ 1.200,50".
func FormatMoney(cents int64) string {
	reais := strconv.FormatInt(cents/100, 10)
	// Thousands separators, from the right.
	var b strings.Builder
	for i, digit := range reais {
		if i > 0 && (len(reais)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(digit)
	}
	return fmt.Sprintf("R$ %s,%02d", b.String(), cents%100)
}

// FormatDate turns "2026-12-15" into "15/12/2026".
func FormatDate(iso string) string {
	t, err := time.Parse(time.DateOnly, iso)
	if err != nil {
		return iso
	}
	return t.Format("02/01/2006")
}

func addDay(iso string) string {
	t, err := time.Parse(time.DateOnly, iso)
	if err != nil {
		return iso
	}
	return t.AddDate(0, 0, 1).Format(time.DateOnly)
}
