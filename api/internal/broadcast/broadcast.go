// Package broadcast is how the HTTP handlers tell a board's open WebSockets
// what they just saved. The realtime package delivers it.
package broadcast

import "context"

// ChangeIDHeader carries the id the app gave a write, so the broadcast of it
// can say whose it is and the sender can ignore its own.
const ChangeIDHeader = "X-Change-Id"

// A Message's Type is one of these.
const (
	// Change is a Board change that was saved.
	Change = "change"
	// BoardUpdated is a board's new name and description.
	BoardUpdated = "board"
	// BoardDeleted says the board is gone.
	BoardDeleted = "deleted"
	// PresenceChanged carries who has the board open now.
	PresenceChanged = "presence"
	// MemberRemoved says that someone left the board or was removed from it.
	MemberRemoved = "memberRemoved"
	// Pong answers an app's ping, on its connection only.
	Pong = "pong"
	// Joined and Refused answer an app that asks for another board on its open
	// WebSocket, which only a server of our own can do.
	Joined  = "joined"
	Refused = "refused"
)

type Message struct {
	Type string `json:"type"`
	// BoardID is set by a server of our own, and tells the app that its WebSocket
	// can have several boards. On API Gateway each has one.
	BoardID string `json:"boardId,omitempty"`
	// ID is the sender's id for the write that caused this message, if any, or
	// that of the question that Joined and Refused answer.
	ID     string  `json:"id,omitempty"`
	Change any     `json:"change,omitempty"`
	Board  *Detail `json:"board,omitempty"`
	// People is everyone with the board open, for PresenceChanged.
	People []Person `json:"people,omitempty"`
	// Member is the id of who is no longer a member, for MemberRemoved.
	Member string `json:"member,omitempty"`
}

// Person is a member with a board open.
type Person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Detail is what a board's header shows: the fields that changed.
type Detail struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// Broadcaster pushes a message to the open connections of one board. It is
// best-effort: a failed push never fails the save it follows.
type Broadcaster interface {
	Broadcast(ctx context.Context, boardID string, message Message)
	// Disconnect ends the connections that someone who is no longer a member
	// has open on the board, and tells them so. Unlike a push it must not fail
	// unnoticed: without an error, nothing more of the board reaches them.
	Disconnect(ctx context.Context, boardID, userID string) error
}

// Roster says who has a board open right now: one Person each, however many
// tabs they have it open in. With nobody there the list is empty, not nil.
type Roster interface {
	Present(ctx context.Context, boardID string) []Person
}
