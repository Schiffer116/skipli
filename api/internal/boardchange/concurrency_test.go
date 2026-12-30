package boardchange

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
)

const (
	editTask       = "edit"
	moveToCard2    = "move to c2"
	moveToCard3    = "move to c3"
	moveWithinCard = "move within c1"
	removeTask     = "delete"
)

// taskChanges are changes to task t1, made by people who all see it in c1.
func taskChanges() map[string]Change {
	name, before := "edited", "t0"
	return map[string]Change{
		editTask:       {Type: UpdateTask, BoardID: "b1", CardID: "c1", TaskID: "t1", Name: &name},
		moveToCard2:    {Type: MoveTask, BoardID: "b1", CardID: "c1", TaskID: "t1", NewCardID: "c2"},
		moveToCard3:    {Type: MoveTask, BoardID: "b1", CardID: "c1", TaskID: "t1", NewCardID: "c3"},
		moveWithinCard: {Type: MoveTask, BoardID: "b1", CardID: "c1", TaskID: "t1", NewCardID: "c1", AfterID: &before},
		removeTask:     {Type: DeleteTask, BoardID: "b1", CardID: "c1", TaskID: "t1"},
	}
}

func seedTask(missing ...string) *awsfake.Table {
	table := awsfake.NewTable()
	seed(table, []tableCard{
		{ID: "c1", Tasks: []tableTask{{ID: "t0"}, {ID: "t1", Name: "original", Description: "text", Status: "pending"}}},
		{ID: "c2"}, {ID: "c3"},
	})
	for _, item := range table.Items() {
		if item["ID"] != nil && item["ID"].(map[string]any)["S"] == "t1" {
			for _, name := range missing {
				delete(item, name)
			}
		}
	}
	return table
}

// locate returns the cards that hold t1, and its name there.
func locate(table *awsfake.Table) (cards []string, name string) {
	for _, item := range table.Items() {
		if item["CardID"] != nil && item["ID"].(map[string]any)["S"] == "t1" {
			cards = append(cards, item["CardID"].(map[string]any)["S"].(string))
			name = item["Name"].(map[string]any)["S"].(string)
		}
	}
	return cards, name
}

// interleave applies first, and all of second just before call number n of
// first. reached is false when first makes fewer calls.
func interleave(t *testing.T, table *awsfake.Table, first, second Change, n int) (firstErr, secondErr error, reached bool) {
	t.Helper()
	var store *Store
	calls := 0
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if !reached {
			if calls++; calls == n {
				reached = true
				secondErr = store.Apply(context.Background(), second)
			}
		}
		return table.Respond(op, body)
	})
	store = NewStore(fake.DynamoDB(), "Skipli")
	firstErr = store.Apply(context.Background(), first)
	return firstErr, secondErr, reached
}

// Whatever moment of one change another arrives at, both take effect.
func TestConcurrentChangesOfATaskAreBothKept(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		card, name    string // where the task ends, or "" when deleted
	}{
		{moveToCard2, editTask, "c2", "edited"},
		{editTask, moveToCard2, "c2", "edited"},
		{moveWithinCard, editTask, "c1", "edited"},
		{editTask, moveWithinCard, "c1", "edited"},
		{moveToCard2, moveToCard3, "c2", "original"},
		{moveWithinCard, moveToCard2, "c1", "original"},
		{removeTask, moveToCard2, "", ""},
	} {
		for n := 1; ; n++ {
			table := seedTask()
			firstErr, secondErr, reached := interleave(t, table, taskChanges()[tc.first], taskChanges()[tc.second], n)
			if !reached {
				break
			}
			t.Run(fmt.Sprintf("%s, %s before call %d", tc.first, tc.second, n), func(t *testing.T) {
				if firstErr != nil || secondErr != nil {
					t.Fatalf("%s: %v, %s: %v; want both accepted", tc.first, firstErr, tc.second, secondErr)
				}
				cards, name := locate(table)
				if tc.card == "" {
					if len(cards) != 0 {
						t.Errorf("task is still in %v, want it deleted", cards)
					}
					return
				}
				if len(cards) != 1 || cards[0] != tc.card || name != tc.name {
					t.Errorf("task is %q in %v, want %q in %s only", name, cards, tc.name, tc.card)
				}
			})
		}
	}
}

// A deleted task isn't brought back by a move that had already read it.
func TestMoveOfATaskDeletedMeanwhileIsNotFound(t *testing.T) {
	for n := 1; n <= 3; n++ {
		table := seedTask()
		err, _, _ := interleave(t, table, taskChanges()[moveToCard2], taskChanges()[removeTask], n)
		wantStatus(t, err, http.StatusNotFound, "task")
		if cards, _ := locate(table); len(cards) != 0 {
			t.Errorf("deleted before call %d: task is back in %v", n, cards)
		}
	}
}

// Items written before a field existed lack it.
func TestMoveOfATaskWithoutEveryField(t *testing.T) {
	table := seedTask("Description", "Status")
	fake := awsfake.New(t, table.Respond)
	if err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[moveToCard2]); err != nil {
		t.Fatal(err)
	}
	if cards, name := locate(table); len(cards) != 1 || cards[0] != "c2" || name != "original" {
		t.Errorf("task is %q in %v, want it in c2", name, cards)
	}
	if calls := fake.Calls("TransactWriteItems"); len(calls) != 1 {
		t.Errorf("took %d transactions, want 1", len(calls))
	}
}

// DynamoDB rejects a write to an item that a transaction is writing, and the
// other way round. Neither is a reason to lose the change.
func TestWritesThatMeetATransactionAreRepeated(t *testing.T) {
	for change, conflict := range map[string]func() (int, any){
		moveToCard2: canceled("TransactionConflict", "None", "None"),
		editTask: func() (int, any) {
			return 400, map[string]any{"__type": "TransactionConflictException", "message": "conflict"}
		},
		moveWithinCard: func() (int, any) {
			return 400, map[string]any{"__type": "TransactionConflictException", "message": "conflict"}
		},
		removeTask: func() (int, any) {
			return 400, map[string]any{"__type": "TransactionConflictException", "message": "conflict"}
		},
	} {
		table := seedTask()
		conflicts := 0
		fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
			if op != "GetItem" && op != "Query" && conflicts == 0 {
				conflicts++
				return conflict()
			}
			return table.Respond(op, body)
		})
		if err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[change]); err != nil {
			t.Errorf("%s: got %v, want it applied", change, err)
		}
	}
}

// A task that keeps changing is a failure, which the app sends again, and not
// "not found", which it drops.
func TestTaskThatKeepsChangingIsAFailure(t *testing.T) {
	table := seedTask()
	fake := awsfake.New(t, func(op string, body map[string]any) (int, any) {
		if op == "TransactWriteItems" {
			return canceled("ConditionalCheckFailed", "None", "None")()
		}
		return table.Respond(op, body)
	})
	err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[moveToCard2])
	wantStatus(t, err, http.StatusInternalServerError, "")
	if got := len(fake.Calls("TransactWriteItems")); got != maxConflictAttempts {
		t.Errorf("tried %d times, want %d", got, maxConflictAttempts)
	}
}

// outdatedReads answers reads from outdated, as DynamoDB may for a moment
// after a write, unless they ask for a consistent answer from table.
func outdatedReads(table, outdated *awsfake.Table) func(op string, body map[string]any) (int, any) {
	return func(op string, body map[string]any) (int, any) {
		if (op == "GetItem" || op == "Query") && body["ConsistentRead"] != true {
			return outdated.Respond(op, body)
		}
		return table.Respond(op, body)
	}
}

// A task that was created, or moved to another card, a moment ago can be
// missing from a read that isn't consistent. It is changed all the same.
func TestChangesOfATaskMissingFromAnOutdatedRead(t *testing.T) {
	for _, tc := range []struct {
		change, name string
		cards        func(card string) []string // where the task ends
	}{
		{editTask, "edited", func(card string) []string { return []string{card} }},
		{moveToCard3, "original", func(string) []string { return []string{"c3"} }},
		{removeTask, "", func(string) []string { return nil }},
	} {
		for _, card := range []string{"c1", "c2"} { // the change saw it in c1
			t.Run(tc.change+", task in "+card, func(t *testing.T) {
				outdated := awsfake.NewTable()
				seed(outdated, []tableCard{{ID: "c1", Tasks: []tableTask{{ID: "t0"}}}, {ID: "c2"}, {ID: "c3"}})
				table := awsfake.NewTable()
				cards := []tableCard{{ID: "c1", Tasks: []tableTask{{ID: "t0"}}}, {ID: "c2"}, {ID: "c3"}}
				i := map[string]int{"c1": 0, "c2": 1}[card]
				cards[i].Tasks = append(cards[i].Tasks, tableTask{ID: "t1", Name: "original", Status: "pending"})
				seed(table, cards)

				fake := awsfake.New(t, outdatedReads(table, outdated))
				err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[tc.change])
				if err != nil {
					t.Errorf("got %v, want it applied", err)
				}
				want := tc.cards(card)
				if got, name := locate(table); !slices.Equal(got, want) || name != tc.name {
					t.Errorf("task is %q in %v, want %q in %v", name, got, tc.name, want)
				}
			})
		}
	}
}

// Only a change of a task that isn't found pays for consistent reads. An edit
// reads nothing until its first write finds no task.
func TestReadUnitsOfTaskChanges(t *testing.T) {
	for _, tc := range []struct {
		change        string
		present, gone float64
	}{
		{editTask, 0, 1},
		{moveWithinCard, 1, 3},
		{moveToCard2, 1, 3},
		{removeTask, 0.5, 3},
	} {
		for _, gone := range []bool{false, true} {
			table, want := seedTask(), tc.present
			if gone {
				want = tc.gone
				table = awsfake.NewTable()
				seed(table, []tableCard{{ID: "c1", Tasks: []tableTask{{ID: "t0"}}}, {ID: "c2"}})
			}
			fake := awsfake.New(t, table.Respond)
			err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[tc.change])
			if gone && tc.change != removeTask {
				wantStatus(t, err, http.StatusNotFound, "task")
			} else if err != nil {
				t.Errorf("%s: %v", tc.change, err)
			}
			if read, _ := table.Units(); read != want {
				t.Errorf("%s, task gone %v: %v read units, want %v", tc.change, gone, read, want)
			}
		}
	}
}

// An edit of a task that a teammate has moved pays for the write that missed
// it, one consistent search and the write that finds it.
func TestUnitsOfEditingAMovedTask(t *testing.T) {
	table := awsfake.NewTable()
	seed(table, []tableCard{{ID: "c1"}, {ID: "c2", Tasks: []tableTask{{ID: "t1", Name: "original"}}}})
	fake := awsfake.New(t, table.Respond)
	if err := NewStore(fake.DynamoDB(), "Skipli").Apply(context.Background(), taskChanges()[editTask]); err != nil {
		t.Fatal(err)
	}
	if cards, name := locate(table); !slices.Equal(cards, []string{"c2"}) || name != "edited" {
		t.Errorf("task is %q in %v, want it edited in c2", name, cards)
	}
	if read, write := table.Units(); read != 1 || write != 2 {
		t.Errorf("took %v read and %v write units, want 1 and 2", read, write)
	}
}
