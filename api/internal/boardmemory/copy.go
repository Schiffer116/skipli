package boardmemory

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	// Stray are the tasks in no card.
	Stray board.TaskCount
	// groups are all the cards, in their order. They follow from Cards.
	groups atomic.Pointer[[]*group]
	// latest is how the board was last answered. Without it the same answer is made
	// again.
	latest atomic.Pointer[heading]
}

// Card is a card with its tasks, as JSON.
type Card struct {
	ID    string
	Text  []byte
	Tasks board.TaskCount
}

// group is cards that follow each other and are compressed together, as a short
// text by itself gets hardly any shorter.
type group struct {
	cards []*Card
	// length is that of the texts with what separates them.
	length int
	// compressed is the texts as a piece of an answer, once someone needed it. Most
	// people who open a board have it already and are only told so.
	compressed piece
}

// groupLength is from when on a group takes no more cards. Longer groups compress
// better, but an edit makes all of its group again.
const groupLength = 4 << 10

// piece is compressed when it is first needed. Until then others may do the same
// work, for the same result.
type piece struct{ made atomic.Pointer[[]byte] }

// size is how long the piece is, or may become.
func (p *piece) size(length int) int {
	if made := p.made.Load(); made != nil {
		return len(*made)
	}
	return length
}

func (p *piece) of(texts func() [][]byte) []byte {
	if made := p.made.Load(); made != nil {
		return *made
	}
	made := compression.Piece(texts()...)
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
		Stray: whole.Stray,
	}
	for i, m := range c.Board.Members {
		c.Board.Members[i] = board.Member{ID: strings.Clone(m.ID), Email: strings.Clone(m.Email)}
	}
	for i, card := range whole.Cards {
		c.Cards[i] = newCard(card, encode(card))
	}
	return c
}

// grouped gives back the cards in groups. It takes over those of before that have
// the same cards, for what is compressed already.
func (c *Copy) grouped(before []*group) []*group {
	if made := c.groups.Load(); made != nil {
		return *made
	}
	known := make(map[*Card]*group, len(before))
	for _, g := range before {
		known[g.cards[0]] = g
	}
	var groups []*group
	for first := 0; first < len(c.Cards); {
		length, end := len(c.Cards[first].Text), first+1
		for ; end < len(c.Cards) && length < groupLength; end++ {
			length += len(separator) + len(c.Cards[end].Text)
		}
		cards := c.Cards[first:end]
		g := known[cards[0]]
		if g == nil || !slices.Equal(g.cards, cards) {
			g = &group{cards: slices.Clone(cards), length: length}
		}
		groups = append(groups, g)
		first = end
	}
	c.groups.Store(&groups)
	return groups
}

func (g *group) texts() [][]byte {
	texts := make([][]byte, 0, 2*len(g.cards)-1)
	for i, card := range g.cards {
		if i > 0 {
			texts = append(texts, []byte(separator))
		}
		texts = append(texts, card.Text)
	}
	return texts
}

func newCard(card board.Card, text []byte) *Card {
	c := &Card{ID: strings.Clone(card.ID), Text: text}
	for _, task := range card.Tasks {
		c.Tasks.Add(task.Status)
	}
	return c
}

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
// remember later. So a group that isn't compressed yet counts as if that saved
// nothing.
func (c *Copy) Size() int64 {
	const perBoard, perMember, perCard, perGroup = 770, 200, 110, 90
	const longestName = 200 // 50 characters of up to 4 bytes
	b := &c.Board
	size := perBoard + 2*(len(b.Name)+len(b.Description))
	for _, m := range b.Members {
		size += perMember + longestName + len(m.Email)
	}
	for _, card := range c.Cards {
		size += perCard + len(card.Text)
	}
	for _, g := range c.grouped(nil) {
		size += perGroup + g.compressed.size(g.length)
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
			groups := c.grouped(nil)
			pieces := append(make([][]byte, 0, 2*len(groups)+2), h.compressed.of(func() [][]byte { return [][]byte{c.head(names)} }))
			for i, g := range groups {
				if i > 0 {
					pieces = append(pieces, compressedSeparator)
				}
				pieces = append(pieces, g.compressed.of(g.texts))
			}
			return compression.Join(append(pieces, compressedEnding), h.checksum, h.length)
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
	texts := append(make([][]byte, 0, 2*len(c.Cards)+2), c.head(names))
	for i, card := range c.Cards {
		if i > 0 {
			texts = append(texts, []byte(separator))
		}
		texts = append(texts, card.Text)
	}
	return append(texts, []byte(ending))
}

// head is the text ahead of the first card.
func (c *Copy) head(names []string) []byte {
	whole := c.Board.Named(names)
	whole.Cards = []board.Card{}
	return bytes.TrimSuffix(encode(whole), []byte("]}"))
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
// only the ids: those are not in changed. It fails with errAmbiguous for a task that
// the board has twice, as the table may change the other one, and for a board with
// stray tasks, as they would have to be followed too.
func (c *Copy) reduce(change boardchange.Change) (cards []board.Card, changed map[string]bool, err error) {
	whole := c.Board
	whole.Cards = make([]board.Card, len(c.Cards))
	changed = map[string]bool{}
	if c.Stray.All > 0 {
		return nil, nil, errAmbiguous
	}
	task, found := start(change.TaskID), 0
	for i, card := range c.Cards {
		// Inside a text the quotes would be escaped, so this finds only the task.
		tasks := 0
		if change.TaskID != "" {
			tasks = card.count(change.TaskID, task)
			found += tasks
		}
		concerned := change.Type == boardchange.CleanUp || card.ID == change.CardID || card.ID == change.NewCardID || tasks > 0
		if concerned {
			whole.Cards[i], changed[card.ID] = card.decode(), true
		} else {
			whole.Cards[i] = board.Card{ID: card.ID}
		}
	}
	if found > 1 {
		return nil, nil, errAmbiguous
	}
	if change.Type == boardchange.CreateCard {
		changed[change.CardID] = true
	}
	err = boardchange.Reduce(&whole, change)
	return whole.Cards, changed, err
}

// start is how the text of a card or task with this id begins. No name or
// description can contain it, as quotation marks are escaped there.
func start(id string) []byte { return []byte(`{"id":` + string(encode(id))) }

// count is how many tasks of the card have the id that task is the start of.
func (c *Card) count(id string, task []byte) int {
	count := bytes.Count(c.Text, task)
	if c.ID == id {
		count-- // the card itself
	}
	return count
}

// cardOf is the id of the card that a task is in, or nothing where the copy can't
// tell for certain which one the table would find.
func (c *Copy) cardOf(taskID string) string {
	if taskID == "" || c.Stray.All > 0 {
		return ""
	}
	task, in, found := start(taskID), "", 0
	for _, card := range c.Cards {
		if n := card.count(taskID, task); n > 0 {
			in, found = card.ID, found+n
		}
	}
	if found != 1 {
		return ""
	}
	return in
}

var errAmbiguous = errors.New("the board has a task twice or in no card")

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
			next.Cards[i] = newCard(card, text)
		}
	}
	next.grouped(c.grouped(nil))
	return next
}
