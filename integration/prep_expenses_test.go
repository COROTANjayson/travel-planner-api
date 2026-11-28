package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/itinerary"
	"travel-planner/travel-planner-api/internal/prep"
)

// prepExpenseScenario covers expenses linked to prep tasks: whole-trip costs,
// cross-trip rejection, several expenses, retried task creation, a task moving
// to another activity, and deleting the task.
func prepExpenseScenario(t *testing.T, ctx context.Context, pool *pgxpool.Pool, trip, otherTrip int64, users []int64, request func(int64, string, string, any, string, int, any)) {
	t.Helper()
	owner, editor, member := users[0], users[1], users[2]
	base := fmt.Sprintf("/api/v1/trips/%d", trip)
	var resort, tour itinerary.Activity
	request(owner, "POST", base+"/activities", map[string]any{"title": "Lio resort", "starts_at": "2026-10-02T01:00:00Z", "ends_at": "2026-10-02T03:00:00Z", "time_zone": "Asia/Manila"}, "", 201, &resort)
	request(owner, "POST", base+"/activities", map[string]any{"title": "Kayak tour", "starts_at": "2026-10-03T01:00:00Z", "ends_at": "2026-10-03T03:00:00Z", "time_zone": "Asia/Manila"}, "", 201, &tour)

	// Retried task creation returns the first task; a changed body is a conflict.
	taskIn := prep.CreateInput{Title: "Reserve room", Kind: prep.KindOnePerson, ActivityID: &resort.ID}
	var task, retried prep.Task
	request(owner, "POST", base+"/prep-tasks", taskIn, "task-room", 201, &task)
	request(owner, "POST", base+"/prep-tasks", taskIn, "task-room", 200, &retried)
	if retried.ID != task.ID {
		t.Fatalf("retry made a second task: %d and %d", task.ID, retried.ID)
	}
	changed := taskIn
	changed.Title = "Something else"
	request(owner, "POST", base+"/prep-tasks", changed, "task-room", 409, nil)
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM prep_tasks WHERE trip_id=$1 AND title='Reserve room'`, trip).Scan(&count); err != nil || count != 1 {
		t.Fatalf("retries stored %d tasks: %v", count, err)
	}
	var wholeTrip prep.Task
	request(owner, "POST", base+"/prep-tasks", prep.CreateInput{Title: "Book flights", Kind: prep.KindOnePerson}, "", 201, &wholeTrip)
	var foreign prep.Task
	request(owner, "POST", fmt.Sprintf("/api/v1/trips/%d/prep-tasks", otherTrip), prep.CreateInput{Title: "Elsewhere", Kind: prep.KindOnePerson}, "", 201, &foreign)

	shares := []expenses.Share{{UserID: owner}, {UserID: editor}}
	cost := func(task int64, description, currency, amount string) expenses.ExpenseInput {
		return expenses.ExpenseInput{PrepTaskID: task, Description: description, Currency: currency, Amount: amount, Date: "2026-10-02", SplitMode: "equal", Shares: shares}
	}
	// An unpaid whole-trip task cost needs no activity.
	var flights expenses.Record
	request(owner, "POST", base+"/expenses", cost(wholeTrip.ID, "Flights", "PHP", "800000"), "task-flights", 201, &flights)
	if flights.PrepTaskID != wholeTrip.ID || flights.PrepTaskName != "Book flights" || flights.ActivityID != 0 {
		t.Fatalf("whole-trip cost: %+v", flights)
	}
	request(owner, "POST", base+"/expenses", cost(foreign.ID, "Elsewhere", "PHP", "100"), "task-foreign", 400, nil)
	mismatch := cost(task.ID, "Mismatch", "PHP", "100")
	mismatch.ActivityID = tour.ID
	request(owner, "POST", base+"/expenses", mismatch, "task-mismatch", 400, nil)
	request(member, "POST", base+"/expenses", cost(task.ID, "Member plan", "PHP", "100"), "task-member", 403, nil)

	// Several expenses on one task take its activity; currencies stay separate.
	var room, fee expenses.Record
	request(owner, "POST", base+"/expenses", cost(task.ID, "Room", "PHP", "440000"), "task-room-cost", 201, &room)
	request(editor, "POST", base+"/expenses", cost(task.ID, "Booking fee", "USD", "2000"), "task-fee", 201, &fee)
	for _, r := range []expenses.Record{room, fee} {
		if r.PrepTaskID != task.ID || r.ActivityID != resort.ID || r.ActivityName != "Lio resort" {
			t.Fatalf("task cost did not follow the task's activity: %+v", r)
		}
	}
	payment := expenses.TransactionInput{ExpenseID: room.ID, PayerID: owner, Currency: "PHP", Amount: "100000", Date: "2026-10-02"}
	request(editor, "POST", base+"/expense_payments", payment, "room-deposit", 201, nil)

	// Moving the task moves its expenses, keeps amounts, and makes old versions stale.
	newTitle := "Reserve resort room"
	request(owner, "PUT", fmt.Sprintf("%s/prep-tasks/%d", base, task.ID), prep.UpdateInput{Title: newTitle, ActivityID: &tour.ID}, "", 200, nil)
	var moved expenses.Record
	request(owner, "GET", fmt.Sprintf("%s/expenses/%d", base, room.ID), nil, "", 200, &moved)
	if moved.ActivityID != tour.ID || moved.ActivityName != "Kayak tour" || moved.Amount != room.Amount || moved.Version <= room.Version || moved.PrepTaskName != newTitle {
		t.Fatalf("expense did not follow the task: before %+v after %+v", room, moved)
	}
	stale := cost(0, "Room", "PHP", "440000")
	stale.Version = room.Version
	request(owner, "PUT", fmt.Sprintf("%s/expenses/%d", base, room.ID), stale, "", 409, nil)
	// Callers that omit prep_task_id keep the link.
	stale.Version = moved.Version
	stale.Description = "Room, 2 nights"
	var kept expenses.Record
	request(owner, "PUT", fmt.Sprintf("%s/expenses/%d", base, room.ID), stale, "", 200, &kept)
	if kept.PrepTaskID != task.ID || kept.ActivityID != tour.ID {
		t.Fatalf("omitted prep_task_id dropped the link: %+v", kept)
	}
	relink := stale
	relink.Version = kept.Version
	relink.PrepTaskID = wholeTrip.ID
	request(owner, "PUT", fmt.Sprintf("%s/expenses/%d", base, room.ID), relink, "", 400, nil)

	// Deleting the task detaches its expenses and keeps the ledger, activity and payments.
	request(owner, "DELETE", fmt.Sprintf("%s/prep-tasks/%d", base, task.ID), nil, "", 204, nil)
	var l expenses.Ledger
	request(owner, "GET", base+"/expense-ledger", nil, "", 200, &l)
	found := 0
	for _, e := range l.Expenses {
		if e.ID == room.ID || e.ID == fee.ID {
			found++
			if e.PrepTaskID != 0 || e.PrepTaskName != newTitle || e.ActivityID != tour.ID {
				t.Fatalf("deleted task's expense lost its context: %+v", e)
			}
			if e.ID == room.ID && e.Version <= kept.Version {
				t.Fatalf("detaching did not advance the version: %+v", e)
			}
		}
	}
	paid := false
	for _, p := range l.Payments {
		paid = paid || p.ExpenseID == room.ID
	}
	if found != 2 || !paid {
		t.Fatalf("deleting the task lost ledger records: found %d, payment kept %v", found, paid)
	}
	// A detached whole-trip cost keeps enough context for edits and previews.
	request(owner, "DELETE", fmt.Sprintf("%s/prep-tasks/%d", base, wholeTrip.ID), nil, "", 204, nil)
	flights = expenses.Record{ID: flights.ID}
	request(owner, "GET", fmt.Sprintf("%s/expenses/%d", base, flights.ID), nil, "", 200, &flights)
	detached := cost(0, "Updated flights", "PHP", "850000")
	detached.Version = flights.Version
	request(owner, "POST", fmt.Sprintf("%s/expenses/%d/cost-preview", base, flights.ID), detached, "", 200, nil)
	request(owner, "PUT", fmt.Sprintf("%s/expenses/%d", base, flights.ID), detached, "", 200, &flights)
	if flights.PrepTaskID != 0 || flights.PrepTaskName != "Book flights" || flights.ActivityID != 0 || flights.Amount != "850000" {
		t.Fatalf("detached whole-trip cost lost its context: %+v", flights)
	}

	for _, operation := range []string{"move", "delete"} {
		t.Run("activity cost save with task "+operation, func(t *testing.T) {
			var concurrent prep.Task
			request(owner, "POST", base+"/prep-tasks", prep.CreateInput{Title: "Concurrent task", Kind: prep.KindOnePerson, ActivityID: &resort.ID}, "", 201, &concurrent)
			var concurrentCost expenses.Record
			request(owner, "POST", base+"/expenses", cost(concurrent.ID, "Concurrent cost", "PHP", "100"), "concurrent-task-"+operation, 201, &concurrentCost)
			lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			tx, err := pool.Begin(lockCtx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var pid int
			if err := tx.QueryRow(lockCtx, `SELECT pg_backend_pid() FROM trips WHERE id=$1 FOR UPDATE`, trip).Scan(&pid); err != nil {
				t.Fatal(err)
			}
			finished := make(chan error, 1)
			go func() {
				repo := prep.NewRepository(pool)
				if operation == "delete" {
					finished <- repo.Delete(lockCtx, owner, trip, concurrent.ID)
				} else {
					_, err := repo.Update(lockCtx, owner, trip, concurrent.ID, prep.UpdateInput{Title: "Moved task", ActivityID: &tour.ID})
					finished <- err
				}
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting bool
				if err := pool.QueryRow(lockCtx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-finished:
					t.Fatalf("task write finished before the trip unlocked: %v", err)
				case <-lockCtx.Done():
					t.Fatal(lockCtx.Err())
				case <-ticker.C:
				}
			}
			// A waiting task write must not hold a task lock needed by the cost save.
			var taskID int64
			if err := tx.QueryRow(lockCtx, `SELECT id FROM prep_tasks WHERE id=$1 FOR SHARE NOWAIT`, concurrent.ID).Scan(&taskID); err != nil {
				t.Fatalf("task locked before trip: %v", err)
			}
			if _, err := tx.Exec(lockCtx, `UPDATE itinerary_items SET title=title WHERE id=$1`, resort.ID); err != nil {
				t.Fatal(err)
			}
			edit := cost(concurrent.ID, "Edited concurrently", "PHP", "200")
			edit.Version = concurrentCost.Version
			if err := expenses.SaveActivityCosts(lockCtx, tx, owner, trip, resort.ID, []expenses.CostChange{{ID: concurrentCost.ID, ExpenseInput: edit}}, "concurrent-"+operation); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(lockCtx); err != nil {
				t.Fatal(err)
			}
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
		})
	}
}
