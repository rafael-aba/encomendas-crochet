package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// Statuses are stored in English; the frontend shows them in Portuguese
// (Aguardando, Em produção, Pronto, Entregue, Cancelado).
var validStatuses = map[string]bool{
	"waiting":     true,
	"in_progress": true,
	"ready":       true,
	"delivered":   true,
	"cancelled":   true,
}

// orderJSON is an order as the API returns it. It is kept separate from
// store.Order so internal fields (deletedAt, googleEventId, version) never
// leak into responses.
type orderJSON struct {
	ID            string  `json:"id"` // 24 hex characters (a MongoDB ObjectId)
	ClientName    string  `json:"clientName"`
	ClientContact string  `json:"clientContact"`
	Piece         string  `json:"piece"`
	RecipeURL     string  `json:"recipeUrl"`
	PriceCents    int64   `json:"priceCents"`
	DepositCents  int64   `json:"depositCents"`
	DepositPaid   bool    `json:"depositPaid"`
	Status        string  `json:"status"`
	StartDate     *string `json:"startDate"` // null until the start date is known
	DueDate       string  `json:"dueDate"`
	Notes         string  `json:"notes"`
	CreatedAt     string  `json:"createdAt"`
	UpdatedAt     string  `json:"updatedAt"`
	SyncState     string  `json:"syncState"` // pending | synced | error
	SyncError     string  `json:"syncError"`
	// The owner's email, only in the admin's view: the admin sees every
	// user's orders.
	Owner string `json:"owner,omitempty"`
}

func toJSON(o store.Order) orderJSON {
	return orderJSON{
		ID:            o.ID.Hex(),
		ClientName:    o.ClientName,
		ClientContact: o.ClientContact,
		Piece:         o.Piece,
		RecipeURL:     o.RecipeURL,
		PriceCents:    o.PriceCents,
		DepositCents:  o.DepositCents,
		DepositPaid:   o.DepositPaid,
		Status:        o.Status,
		StartDate:     o.StartDate,
		DueDate:       o.DueDate,
		Notes:         o.Notes,
		CreatedAt:     o.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:     o.UpdatedAt.UTC().Format(time.RFC3339),
		SyncState:     o.SyncState,
		SyncError:     o.SyncError,
	}
}

// orderInput is the body of POST /api/orders and PUT /api/orders/{id}.
// startDate may be omitted, null or "" to leave it unset.
type orderInput struct {
	ClientName    string `json:"clientName"`
	ClientContact string `json:"clientContact"`
	Piece         string `json:"piece"`
	RecipeURL     string `json:"recipeUrl"`
	PriceCents    int64  `json:"priceCents"`
	DepositCents  int64  `json:"depositCents"`
	DepositPaid   bool   `json:"depositPaid"`
	Status        string `json:"status"`
	StartDate     string `json:"startDate"`
	DueDate       string `json:"dueDate"`
	Notes         string `json:"notes"`
}

// normalize trims the text fields so " Maria " and "Maria" are the same.
func (in *orderInput) normalize() {
	for _, p := range []*string{&in.ClientName, &in.ClientContact, &in.Piece, &in.RecipeURL,
		&in.Status, &in.StartDate, &in.DueDate, &in.Notes} {
		*p = strings.TrimSpace(*p)
	}
}

// validate returns a message per invalid field, or nil if the input is fine.
func (in orderInput) validate() map[string]string {
	errs := map[string]string{}

	required := func(field, value, message string) {
		if value == "" {
			errs[field] = message
		}
	}
	required("clientName", in.ClientName, "Informe o nome.")
	required("piece", in.Piece, "Descreva a peça.")

	maxLen := func(field, value string, limit int) {
		if utf8.RuneCountInString(value) > limit {
			errs[field] = "Texto muito longo (máximo " + strconv.Itoa(limit) + " caracteres)."
		}
	}
	maxLen("clientName", in.ClientName, 200)
	maxLen("clientContact", in.ClientContact, 200)
	maxLen("piece", in.Piece, 200)
	maxLen("recipeUrl", in.RecipeURL, 2000)
	maxLen("notes", in.Notes, 2000)

	if in.RecipeURL != "" && !isWebURL(in.RecipeURL) {
		errs["recipeUrl"] = "Informe um link válido, começando com http:// ou https://."
	}

	if in.PriceCents < 0 {
		errs["priceCents"] = "O valor não pode ser negativo."
	}
	if in.DepositCents < 0 {
		errs["depositCents"] = "O sinal não pode ser negativo."
	}
	if !validStatuses[in.Status] {
		errs["status"] = "Status inválido."
	}

	due, dueOK := checkDate(errs, "dueDate", in.DueDate, "Informe a data de entrega.")
	if in.StartDate != "" {
		start, startOK := checkDate(errs, "startDate", in.StartDate, "")
		if startOK && dueOK && due.Before(start) {
			errs["dueDate"] = "A entrega não pode ser antes do início."
		}
	}

	if len(errs) == 0 {
		return nil
	}
	return errs
}

// isWebURL reports whether s is an absolute http or https link, so the app
// only ever renders it as a link the browser opens as a web page.
func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// checkDate requires value to be a real calendar date in YYYY-MM-DD form.
func checkDate(errs map[string]string, field, value, missing string) (time.Time, bool) {
	if value == "" {
		errs[field] = missing
		return time.Time{}, false
	}
	t, err := time.Parse(time.DateOnly, value)
	if err != nil {
		errs[field] = "Data inválida."
		return time.Time{}, false
	}
	return t, true
}

// readOrderInput decodes, normalizes and validates an order body, writing
// the error response itself when something is wrong.
func readOrderInput(w http.ResponseWriter, r *http.Request, defaultStatus string) (orderInput, bool) {
	var in orderInput
	if !readJSON(w, r, &in) {
		return in, false
	}
	in.normalize()
	if in.Status == "" {
		in.Status = defaultStatus
	}
	if errs := in.validate(); errs != nil {
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "Verifique os campos destacados.", Fields: errs})
		return in, false
	}
	return in, true
}

// fields turns validated input into what the store saves; "" for the
// start date means "not known yet" (null).
func (in orderInput) fields() store.OrderFields {
	var start *string
	if in.StartDate != "" {
		start = &in.StartDate
	}
	return store.OrderFields{
		ClientName:    in.ClientName,
		ClientContact: in.ClientContact,
		Piece:         in.Piece,
		RecipeURL:     in.RecipeURL,
		PriceCents:    in.PriceCents,
		DepositCents:  in.DepositCents,
		DepositPaid:   in.DepositPaid,
		Status:        in.Status,
		StartDate:     start,
		DueDate:       in.DueDate,
		Notes:         in.Notes,
	}
}

func now() time.Time { return store.Stamp(time.Now()) }

// The orders a request may read: the user's own, or everyone's for the
// admin. RequireSession guarantees a user session names its user.
func readScope(r *http.Request) store.Owner {
	sess := auth.SessionFrom(r.Context())
	if sess.Role == store.RoleAdmin {
		return store.AnyOwner()
	}
	return store.OwnedBy(sess.UserID)
}

// The user a write is for. Admin sessions never get this far: they're
// read-only (auth.ReadOnlyForAdmin).
func userOf(r *http.Request) bson.ObjectID { return auth.SessionFrom(r.Context()).UserID }

func isAdmin(r *http.Request) bool { return auth.RoleFrom(r.Context()) == store.RoleAdmin }

// pathID reads {id} from the URL. A malformed id is reported as not found:
// from the caller's point of view there is no such order either way.
func pathID(w http.ResponseWriter, r *http.Request) (bson.ObjectID, bool) {
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		writeNotFound(w)
		return bson.ObjectID{}, false
	}
	return id, true
}

func writeNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "Encomenda não encontrada.")
}

// GET /api/orders?view=active|done
func (s *server) listOrders(w http.ResponseWriter, r *http.Request) {
	var (
		orders []store.Order
		err    error
	)
	switch r.URL.Query().Get("view") {
	case "", "active":
		orders, err = s.st.ListOpenOrders(r.Context(), readScope(r))
	case "done":
		orders, err = s.st.ListDoneOrders(r.Context(), readScope(r))
	default:
		writeError(w, http.StatusBadRequest, `O parâmetro view deve ser "active" ou "done".`)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var emails map[bson.ObjectID]string
	if isAdmin(r) {
		if emails, err = s.st.UserEmails(r.Context()); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	out := make([]orderJSON, len(orders))
	for i, o := range orders {
		out[i] = toJSON(o)
		out[i].Owner = emails[o.UserID]
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/orders
func (s *server) createOrder(w http.ResponseWriter, r *http.Request) {
	in, ok := readOrderInput(w, r, "waiting")
	if !ok {
		return
	}
	o, err := s.st.CreateOrder(r.Context(), userOf(r), in.fields(), now())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.nudge()
	w.Header().Set("Location", "/api/orders/"+o.ID.Hex())
	writeJSON(w, http.StatusCreated, toJSON(o))
}

// GET /api/orders/{id}
func (s *server) getOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	o, err := s.st.GetOrder(r.Context(), readScope(r), id)
	s.writeOrder(w, r, o, err)
}

// PUT /api/orders/{id} replaces the whole order, so status is required.
func (s *server) updateOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := readOrderInput(w, r, "")
	if !ok {
		return
	}
	o, err := s.st.UpdateOrder(r.Context(), userOf(r), id, in.fields(), now())
	if err == nil {
		s.nudge()
	}
	s.writeOrder(w, r, o, err)
}

// PATCH /api/orders/{id}/status with {"status": "ready"}: the quick status
// change from the list screen.
func (s *server) updateOrderStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validStatuses[in.Status] {
		writeJSON(w, http.StatusBadRequest, errorBody{
			Error:  "Verifique os campos destacados.",
			Fields: map[string]string{"status": "Status inválido."},
		})
		return
	}
	o, err := s.st.UpdateOrderStatus(r.Context(), userOf(r), id, in.Status, now())
	if err == nil {
		s.nudge()
	}
	s.writeOrder(w, r, o, err)
}

// DELETE /api/orders/{id}
func (s *server) deleteOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	// Never synced: deleted outright. Has a calendar event: only marked,
	// and the sync worker finishes (see store.DeleteOrder).
	found, err := s.st.DeleteOrder(r.Context(), userOf(r), id, now())
	switch {
	case err != nil:
		s.internalError(w, r, err)
	case !found:
		writeNotFound(w)
	default:
		s.nudge() // a marked order still has a calendar event to remove
		w.WriteHeader(http.StatusNoContent)
	}
}

// writeOrder sends a single order, or the right error for a failed query.
// Another user's order is "not found": its existence isn't revealed.
func (s *server) writeOrder(w http.ResponseWriter, r *http.Request, o store.Order, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeNotFound(w)
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	out := toJSON(o)
	if isAdmin(r) {
		owner, err := s.st.GetUser(r.Context(), o.UserID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.internalError(w, r, err)
			return
		}
		out.Owner = owner.Email
	}
	writeJSON(w, http.StatusOK, out)
}
