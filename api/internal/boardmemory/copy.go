package boardmemory

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"hash/crc32"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Schiffer116/skipli/api/internal/board"
	"github.com/Schiffer116/skipli/api/internal/boardchange"
	"github.com/Schiffer116/skipli/api/internal/compression"
)

// Copy is a board as the table has it, without its members' names, which belong
// to the people. It is never changed: an edit makes another one, which shares the
// cards that stayed the same.
//
// The cards are held as the text that the app gets. As objects, the thousands of
// boards on a server would keep the garbage collector busy.
type Copy struct {
	// Board is everything but the cards.
	Board board.Whole
	Cards []*Card
	// latest is how the board was last answered. Without it the same answer is made
	// again.
	latest atomic.Pointer[heading]
}

// Card is a card with its tasks, as JSON.
type Card struct {
	ID   string
	Text []byte
	// compressed is the text as a piece of an answer, once someone needed it. Most
	// people who open a board have it already and are only told so.
	compressed piece
}

// piece is compressed when it is first needed. Until then others may do the same
// work, for the same result.
type piece struct{ made atomic.Pointer[[]byte] }

// size is how long the piece is, or may become.
func (p *piece) size(text []byte) int {
	if made := p.made.Load(); made != nil {
		return len(*made)
	}
	return len(text)
}

func (p *piece) of(text []byte) []byte {
	if made := p.made.Load(); made != nil {
		return *made
	}
	made := compression.Piece(text)
	p.made.Store(&made)
	return made
}

// heading is what an answer has besides the cards, for certain names of the
// members, and what is known of that whole answer.
type heading struct {
	names      []string
	compressed piece
	tag        string
	checksum   uint32
	length     int
}

// What an answer has after the heading, between the cards and after them.
const separator, ending = ",", "]}\n"

var compressedSeparator, compressedEnding = compression.ShortPiece(separator), compression.ShortPiece(ending)

// newCopy takes over nothing of whole, whose texts are parts of DynamoDB's answer
// and would keep all of it in memory.
func newCopy(whole board.Whole) *Copy {
	c := &Copy{
		Board: board.Whole{
			ID: strings.Clone(whole.ID), Owner: strings.Clone(whole.Owner), Name: strings.Clone(whole.Name),
			Description: strings.Clone(whole.Description), Members: slices.Clone(whole.Members),
		},
		Cards: make([]*Card, len(whole.Cards)),
	}
	for i, m := range c.Board.Members {
		c.Board.Members[i] = board.Member{ID: strings.Clone(m.ID), Email: strings.Clone(m.Email)}
	}
	for i, card := range whole.Cards {
		c.Cards[i] = newCard(card.ID, encode(card))
	}
	return c
}

func newCard(id string, text []byte) *Card { return &Card{ID: strings.Clone(id), Text: text} }

// encode is for boards and cards, which consist of texts and can't fail.
func encode(value any) []byte {
	text, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return bytes.Clone(text) // without room to grow
}

func (c *Card) decode() board.Card {
	var card board.Card
	if err := json.Unmarshal(c.Text, &card); err != nil {
		panic(err)
	}
	return card
}

// Size is about how many bytes of memory a copy takes at most, with all that it may
// remember later. So a card that isn't compressed yet counts as if that saved
// nothing.
func (c *Copy) Size() int64 {
	const perBoard, perMember, perCard = 700, 200, 160
	const longestName = 200 // 50 characters of up to 4 bytes
	b := &c.Board
	size := perBoard + 2*(len(b.Name)+len(b.Description))
	for _, m := range b.Members {
		size += perMember + longestName + len(m.Email)
	}
	for _, card := range c.Cards {
		size += perCard + len(card.Text) + card.compressed.size(card.Text)
	}
	return int64(size)
}

func (c *Copy) isMember(userID string) bool {
	return slices.ContainsFunc(c.Board.Members, func(m board.Member) bool { return m.ID == userID })
}

// answer is what board.Encode makes of the board with these names of its members,
// in their order.
func (c *Copy) answer(names []string) board.Answer {
	h := c.latest.Load()
	if h == nil || !slices.Equal(h.names, names) {
		h = c.newHeading(names)
		c.latest.Store(h)
	}
	answer := board.Answer{Tag: h.tag, Text: func() []byte { return slices.Concat(c.texts(names)...) }}
	if h.length >= compression.MinimumLength {
		answer.Compressed = func() []byte {
			head := h.compressed.of(c.head(names))
			return compression.Join(c.parts(head, compressedSeparator, compressedEnding, func(card *Card) []byte { return card.compressed.of(card.Text) }), h.checksum, h.length)
		}
	}
	return answer
}

func (c *Copy) newHeading(names []string) *heading {
	h := &heading{names: make([]string, len(names))}
	for i, name := range names {
		h.names[i] = strings.Clone(name)
	}
	hash := sha256.New()
	for _, text := range c.texts(names) {
		hash.Write(text)
		h.checksum = crc32.Update(h.checksum, crc32.IEEETable, text)
		h.length += len(text)
	}
	h.tag = board.EntityTag(hash.Sum(nil))
	return h
}

// texts is the answer in parts, the heading first.
func (c *Copy) texts(names []string) [][]byte {
	return c.parts(c.head(names), []byte(separator), []byte(ending), func(card *Card) []byte { return card.Text })
}

// head is the text ahead of the first card.
func (c *Copy) head(names []string) []byte {
	whole := c.Board.Named(names)
	whole.Cards = []board.Card{}
	return bytes.TrimSuffix(encode(whole), []byte("]}"))
}

func (c *Copy) parts(head, separator, ending []byte, of func(*Card) []byte) [][]byte {
	parts := append(make([][]byte, 0, 2*len(c.Cards)+2), head)
	for i, card := range c.Cards {
		if i > 0 {
			parts = append(parts, separator)
		}
		parts = append(parts, of(card))
	}
	return append(parts, ending)
}

// whole is the board as objects.
func (c *Copy) whole() board.Whole {
	whole := c.Board
	whole.Cards = make([]board.Card, len(c.Cards))
	for i, card := range c.Cards {
		whole.Cards[i] = card.decode()
	}
	return whole
}

// reduce gives back the cards after a change, or why it is refused, as
// boardchange.Reduce does. Of the cards that the change doesn't concern it knows
// only the ids: those are not in changed.
func (c *Copy) reduce(change boardchange.Change) (cards []board.Card, changed map[string]bool, err error) {
	whole := c.Board
	whole.Cards = make([]board.Card, len(c.Cards))
	changed = map[string]bool{}
	task := []byte(`{"id":` + string(encode(change.TaskID)))
	for i, card := range c.Cards {
		// Inside a text the quotes would be escaped, so this finds only the task.
		concerned := change.Type == boardchange.CleanUp || card.ID == change.CardID || card.ID == change.NewCardID ||
			change.TaskID != "" && bytes.Contains(card.Text, task)
		if concerned {
			whole.Cards[i], changed[card.ID] = card.decode(), true
		} else {
			whole.Cards[i] = board.Card{ID: card.ID}
		}
	}
	if change.Type == boardchange.CreateCard {
		changed[change.CardID] = true
	}
	err = boardchange.Reduce(&whole, change)
	return whole.Cards, changed, err
}

// with is the board with the cards that reduce gave back.
func (c *Copy) with(cards []board.Card, changed map[string]bool) *Copy {
	held := make(map[string]*Card, len(c.Cards))
	for _, card := range c.Cards {
		held[card.ID] = card
	}
	next := &Copy{Board: c.Board, Cards: make([]*Card, len(cards))}
	for i, card := range cards {
		next.Cards[i] = held[card.ID]
		if !changed[card.ID] {
			continue
		}
		if text := encode(card); next.Cards[i] == nil || !bytes.Equal(text, next.Cards[i].Text) {
			next.Cards[i] = newCard(card.ID, text)
		}
	}
	return next
}
