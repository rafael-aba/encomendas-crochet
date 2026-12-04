package store

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Order is one document in the orders collection.
type Order struct {
	ID            bson.ObjectID `bson:"_id"`
	UserID        bson.ObjectID `bson:"userId"` // the owner: only they see it (and the admin)
	ClientName    string        `bson:"clientName"`
	ClientContact string        `bson:"clientContact"`
	Piece         string        `bson:"piece"`
	Recipe        string        `bson:"recipeUrl"`  // free text now; the key is from when it was a link, kept so stored orders keep it
	PriceCents    int64         `bson:"priceCents"` // centavos: R$ 120,00 is 12000
	DepositCents  int64         `bson:"depositCents"`
	DepositPaid   bool          `bson:"depositPaid"`
	Status        string        `bson:"status"`    // waiting | in_progress | ready | delivered | cancelled
	StartDate     *string       `bson:"startDate"` // "YYYY-MM-DD" or nil: a calendar day, not a moment
	DueDate       string        `bson:"dueDate"`   // "YYYY-MM-DD"
	Notes         string        `bson:"notes"`
	CreatedAt     time.Time     `bson:"createdAt"`
	UpdatedAt     time.Time     `bson:"updatedAt"`
	// Set on delete when the order has a calendar event; the sync worker
	// removes the event and then the document.
	DeletedAt *time.Time `bson:"deletedAt"`

	// Calendar sync bookkeeping.
	GoogleEventID *string    `bson:"googleEventId"`
	SyncState     string     `bson:"syncState"` // pending | synced | error
	SyncError     string     `bson:"syncError"`
	SyncAttempts  int64      `bson:"syncAttempts"`
	NextSyncAt    *time.Time `bson:"nextSyncAt"` // nil: as soon as possible
	SyncedAt      *time.Time `bson:"syncedAt"`
	// +1 on every change. The worker marks an order synced only if the
	// version is still the one it sent, so an edit during a sync is never
	// lost.
	Version int64 `bson:"version"`
}

// OrderFields is what the user edits: everything the API's create and update
// take.
type OrderFields struct {
	ClientName    string
	ClientContact string
	Piece         string
	Recipe        string
	PriceCents    int64
	DepositCents  int64
	DepositPaid   bool
	Status        string
	StartDate     *string
	DueDate       string
	Notes         string
}

func (f OrderFields) set() bson.D {
	return bson.D{
		{Key: "clientName", Value: f.ClientName},
		{Key: "clientContact", Value: f.ClientContact},
		{Key: "piece", Value: f.Piece},
		{Key: "recipeUrl", Value: f.Recipe},
		{Key: "priceCents", Value: f.PriceCents},
		{Key: "depositCents", Value: f.DepositCents},
		{Key: "depositPaid", Value: f.DepositPaid},
		{Key: "status", Value: f.Status},
		{Key: "startDate", Value: f.StartDate},
		{Key: "dueDate", Value: f.DueDate},
		{Key: "notes", Value: f.Notes},
	}
}

var (
	openStatuses = bson.A{"waiting", "in_progress", "ready"}
	doneStatuses = bson.A{"delivered", "cancelled"}
	// notDeleted matches documents whose deletedAt is null or missing.
	notDeleted = bson.E{Key: "deletedAt", Value: nil}
)

// changed is merged into every update the user makes: mark the order for the
// sync worker, skip any retry wait, and bump the version.
func changed(now time.Time, set bson.D) bson.D {
	set = append(set,
		bson.E{Key: "updatedAt", Value: now},
		bson.E{Key: "syncState", Value: "pending"},
		bson.E{Key: "nextSyncAt", Value: nil},
	)
	return bson.D{{Key: "$set", Value: set}, {Key: "$inc", Value: bson.D{{Key: "version", Value: int64(1)}}}}
}

// Owner says whose orders a read covers: one user's (OwnedBy), or
// everyone's (AnyOwner, for the admin). The zero Owner matches nothing, so
// forgetting to set it can't expose other users' orders.
type Owner struct {
	userID bson.ObjectID
	any    bool
}

func OwnedBy(userID bson.ObjectID) Owner { return Owner{userID: userID} }
func AnyOwner() Owner                    { return Owner{any: true} }

func (o Owner) filter() bson.D {
	if o.any {
		return bson.D{}
	}
	return bson.D{{Key: "userId", Value: o.userID}}
}

// mine matches one of the user's orders that hasn't been deleted. Every
// write the user makes goes through it.
func mine(userID, id bson.ObjectID) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "userId", Value: userID}, notDeleted}
}

// ListOpenOrders returns orders still being worked on, most urgent first.
func (s *Store) ListOpenOrders(ctx context.Context, owner Owner) ([]Order, error) {
	return s.findOrders(ctx, owner, openStatuses, 1)
}

// ListDoneOrders returns delivered and cancelled orders, most recent first.
func (s *Store) ListDoneOrders(ctx context.Context, owner Owner) ([]Order, error) {
	return s.findOrders(ctx, owner, doneStatuses, -1)
}

func (s *Store) findOrders(ctx context.Context, owner Owner, statuses bson.A, dir int) ([]Order, error) {
	filter := append(owner.filter(), notDeleted, bson.E{Key: "status", Value: bson.D{{Key: "$in", Value: statuses}}})
	opts := options.Find().SetSort(bson.D{{Key: "dueDate", Value: dir}, {Key: "_id", Value: dir}})
	return s.all(ctx, filter, opts)
}

func (s *Store) all(ctx context.Context, filter any, opts *options.FindOptionsBuilder) ([]Order, error) {
	cur, err := s.orders.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	orders := []Order{} // [] rather than nil, so an empty list encodes as []
	if err := cur.All(ctx, &orders); err != nil {
		return nil, err
	}
	return orders, nil
}

func (s *Store) GetOrder(ctx context.Context, owner Owner, id bson.ObjectID) (Order, error) {
	var o Order
	err := s.orders.FindOne(ctx, append(owner.filter(), bson.E{Key: "_id", Value: id}, notDeleted)).Decode(&o)
	return o, notFound(err)
}

func (s *Store) CreateOrder(ctx context.Context, userID bson.ObjectID, f OrderFields, now time.Time) (Order, error) {
	o := Order{
		ID:            bson.NewObjectID(),
		UserID:        userID,
		ClientName:    f.ClientName,
		ClientContact: f.ClientContact,
		Piece:         f.Piece,
		Recipe:        f.Recipe,
		PriceCents:    f.PriceCents,
		DepositCents:  f.DepositCents,
		DepositPaid:   f.DepositPaid,
		Status:        f.Status,
		StartDate:     f.StartDate,
		DueDate:       f.DueDate,
		Notes:         f.Notes,
		CreatedAt:     now,
		UpdatedAt:     now,
		SyncState:     "pending",
		Version:       1,
	}
	_, err := s.orders.InsertOne(ctx, o)
	return o, err
}

// UpdateOrder replaces the user-editable fields and returns the result.
func (s *Store) UpdateOrder(ctx context.Context, userID, id bson.ObjectID, f OrderFields, now time.Time) (Order, error) {
	return s.updateOne(ctx, userID, id, changed(now, f.set()))
}

func (s *Store) UpdateOrderStatus(ctx context.Context, userID, id bson.ObjectID, status string, now time.Time) (Order, error) {
	return s.updateOne(ctx, userID, id, changed(now, bson.D{{Key: "status", Value: status}}))
}

func (s *Store) updateOne(ctx context.Context, userID, id bson.ObjectID, update bson.D) (Order, error) {
	var o Order
	err := s.orders.FindOneAndUpdate(ctx, mine(userID, id), update,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&o)
	return o, notFound(err)
}

// DeleteOrder removes an order. One that never reached Google Calendar is
// deleted outright; one with an event is only marked, and the sync worker
// deletes the event and then the document, so a delete made while Google
// is unreachable isn't lost. found is false if there was no such order.
func (s *Store) DeleteOrder(ctx context.Context, userID, id bson.ObjectID, now time.Time) (found bool, err error) {
	res, err := s.orders.DeleteOne(ctx, append(mine(userID, id), bson.E{Key: "googleEventId", Value: nil}))
	if err != nil || res.DeletedCount > 0 {
		return err == nil, err
	}
	upd, err := s.orders.UpdateOne(ctx, mine(userID, id),
		changed(now, bson.D{{Key: "deletedAt", Value: now}}))
	if err != nil {
		return false, err
	}
	return upd.MatchedCount > 0, nil
}

// RetryOrderSync skips the rest of an order's retry wait.
func (s *Store) RetryOrderSync(ctx context.Context, userID, id bson.ObjectID) (found bool, err error) {
	res, err := s.orders.UpdateOne(ctx, mine(userID, id),
		bson.D{{Key: "$set", Value: bson.D{{Key: "nextSyncAt", Value: nil}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

// ---------------------------------------------------------------------------
// Sync worker. These include soft-deleted orders, which still need their
// calendar event removed.

// ListOrdersToSync returns up to 50 of the user's orders that are due for a
// sync, oldest change first.
func (s *Store) ListOrdersToSync(ctx context.Context, userID bson.ObjectID, now time.Time) ([]Order, error) {
	filter := bson.D{
		{Key: "userId", Value: userID},
		{Key: "syncState", Value: bson.D{{Key: "$ne", Value: "synced"}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "nextSyncAt", Value: nil}},
			bson.D{{Key: "nextSyncAt", Value: bson.D{{Key: "$lte", Value: now}}}},
		}},
	}
	opts := options.Find().SetSort(bson.D{{Key: "updatedAt", Value: 1}, {Key: "_id", Value: 1}}).SetLimit(50)
	return s.all(ctx, filter, opts)
}

// SetOrderEventID records (or, with nil, clears) the order's event id. It
// doesn't depend on the version: the event exists in Google whatever
// happened to the order meanwhile. found is false when the order was
// deleted outright while the event was being created.
func (s *Store) SetOrderEventID(ctx context.Context, id bson.ObjectID, eventID *string) (found bool, err error) {
	res, err := s.orders.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "googleEventId", Value: eventID}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

// MarkOrderSynced succeeds only if the order still has the version the
// worker sent; otherwise it changed meanwhile and stays pending.
func (s *Store) MarkOrderSynced(ctx context.Context, id bson.ObjectID, version int64, now time.Time) error {
	_, err := s.orders.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "version", Value: version}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "syncState", Value: "synced"},
			{Key: "syncError", Value: ""},
			{Key: "syncAttempts", Value: int64(0)},
			{Key: "nextSyncAt", Value: nil},
			{Key: "syncedAt", Value: now},
		}}})
	return err
}

// MarkOrderSyncFailed records a failure and when to retry. If the order
// changed meanwhile, it's left pending and goes out again at once.
func (s *Store) MarkOrderSyncFailed(ctx context.Context, id bson.ObjectID, version int64, msg string, next time.Time) error {
	_, err := s.orders.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "version", Value: version}},
		bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "syncState", Value: "error"},
				{Key: "syncError", Value: msg},
				{Key: "nextSyncAt", Value: next},
			}},
			{Key: "$inc", Value: bson.D{{Key: "syncAttempts", Value: int64(1)}}},
		})
	return err
}

// PurgeDeletedOrder removes a soft-deleted order once its event is gone.
func (s *Store) PurgeDeletedOrder(ctx context.Context, id bson.ObjectID) error {
	_, err := s.orders.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "deletedAt", Value: bson.D{{Key: "$ne", Value: nil}}}})
	return err
}

// ResetCalendar forgets the user's calendar and the event id of each of
// their orders, so the next sync pass creates a new calendar and sends
// every order again. Used when the calendar was deleted.
//
// Without transactions, the order of the two steps matters: orders first,
// then the calendar id. If the app stops in between, the calendar id is
// still set, the next pass gets a 404 from the old calendar and runs the
// reset again; running it twice is harmless. The version bump stops a sync
// in flight from marking an order synced against the old calendar.
func (s *Store) ResetCalendar(ctx context.Context, userID bson.ObjectID) error {
	_, err := s.orders.UpdateMany(ctx, bson.D{{Key: "userId", Value: userID}}, bson.D{
		{Key: "$set", Value: bson.D{
			{Key: "googleEventId", Value: nil},
			{Key: "syncState", Value: "pending"},
			{Key: "syncError", Value: ""},
			{Key: "syncAttempts", Value: int64(0)},
			{Key: "nextSyncAt", Value: nil},
		}},
		{Key: "$inc", Value: bson.D{{Key: "version", Value: int64(1)}}},
	})
	if err != nil {
		return err
	}
	return s.SetCalendarID(ctx, userID, nil)
}

func notFound(err error) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrNotFound
	}
	return err
}
