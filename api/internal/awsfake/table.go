package awsfake

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Table is an in-memory DynamoDB table, for tests that need writes to be
// read back and for measurements that need its capacity units. It understands
// the operations and expressions this API uses: keys PK and SK, the keys-only
// Member index, projections of whole attributes, SET updates with one REMOVE,
// attribute_exists / attribute_not_exists conditions, and = / begins_with
// comparisons joined by AND.
type Table struct {
	mu         sync.Mutex
	partitions map[string]*partition                // by PK
	members    map[string]map[string]map[string]any // the Member index: by Member, then indexKey
	readUnits  float64
	writeUnits float64
}

type partition struct {
	items map[string]map[string]any // by SK
	keys  []string                  // sorted, or nil when one was added or removed
	load  func() []map[string]any   // makes the items not made yet, if any
}

func NewTable() *Table {
	return &Table{partitions: map[string]*partition{}, members: map[string]map[string]map[string]any{}}
}

// Put stores an item as it is, for seeding a test.
func (t *Table) Put(item map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.put(item)
}

// PutLater has items of a partition made when it is first used, for tables too
// large to make whole. Items in the Member index need Put.
func (t *Table) PutLater(pk string, load func() []map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.partition(pk).load = load
}

// Items returns every item, in key order.
func (t *Table) Items() []map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	var items []map[string]any
	for _, pk := range slices.Sorted(maps.Keys(t.partitions)) {
		items = append(items, t.loaded(pk).sorted()...)
	}
	return items
}

// Units returns the read and write capacity units used so far. Writes to the
// Member index are not counted; edits to cards and tasks cause none.
func (t *Table) Units() (read, write float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.readUnits, t.writeUnits
}

func (t *Table) partition(pk string) *partition {
	p := t.partitions[pk]
	if p == nil {
		p = &partition{items: map[string]map[string]any{}}
		t.partitions[pk] = p
	}
	return p
}

// loaded is a partition with all its items made. One that does not exist is
// empty, and is not created.
func (t *Table) loaded(pk string) *partition {
	p := t.partitions[pk]
	if p == nil {
		return &partition{}
	}
	if load := p.load; load != nil {
		p.load = nil
		for _, item := range load() {
			t.put(item)
		}
	}
	return p
}

// sorted returns the partition's items in key order.
func (p *partition) sorted() []map[string]any {
	if p.keys == nil {
		p.keys = slices.Sorted(maps.Keys(p.items))
	}
	items := make([]map[string]any, 0, len(p.keys))
	for _, sk := range p.keys {
		items = append(items, p.items[sk])
	}
	return items
}

// index returns the keys of one member's items in the Member index.
func (t *Table) index(member string) []map[string]any {
	var items []map[string]any
	for _, key := range slices.Sorted(maps.Keys(t.members[member])) {
		items = append(items, project(t.members[member][key], "PK, SK, Member", nil))
	}
	return items
}

func indexKey(key map[string]any) string { return str(key["PK"]) + "\x00" + str(key["SK"]) }

// get returns nil when there is no such item.
func (t *Table) get(key map[string]any) map[string]any {
	return t.loaded(str(key["PK"])).items[str(key["SK"])]
}

func (t *Table) put(item map[string]any) {
	p, sk := t.partition(str(item["PK"])), str(item["SK"])
	before, exists := p.items[sk]
	if !exists {
		p.keys = nil
	}
	p.items[sk] = item
	delete(t.members[str(before["Member"])], indexKey(item))
	if member := str(item["Member"]); member != "" {
		if t.members[member] == nil {
			t.members[member] = map[string]map[string]any{}
		}
		t.members[member][indexKey(item)] = item
	}
}

func (t *Table) remove(key map[string]any) {
	p, sk := t.loaded(str(key["PK"])), str(key["SK"])
	delete(t.members[str(p.items[sk]["Member"])], indexKey(key))
	delete(p.items, sk)
	p.keys = nil
}

const (
	readUnitSize  = 4096
	writeUnitSize = 1024
	pageSize      = 1 << 20 // of the items a Query reads for one answer
	batchGetLimit = 100     // keys in one BatchGetItem
)

// countRead counts one read of size bytes, where a read that finds nothing
// still uses the minimum.
func (t *Table) countRead(size int, consistent any) {
	units := float64(max(1, (size+readUnitSize-1)/readUnitSize))
	if consistent != true {
		units /= 2
	}
	t.readUnits += units
}

// size is an item's length as DynamoDB bills it. A number's is approximate.
func size(item map[string]any) int {
	total := 0
	for name, v := range item {
		total += len(name)
		for kind, value := range v.(map[string]any) {
			text, _ := value.(string)
			switch kind {
			case "N":
				total += len(text)/2 + 1
			case "BOOL", "NULL":
				total++
			default:
				total += len(text)
			}
		}
	}
	return total
}

// project keeps the attributes a ProjectionExpression names, or all of them
// when there is none.
func project(item map[string]any, expr any, names map[string]any) map[string]any {
	s, _ := expr.(string)
	if s == "" || item == nil {
		return item
	}
	kept := map[string]any{}
	for name := range strings.SplitSeq(s, ",") {
		name = resolve(strings.TrimSpace(name), names)
		if v, ok := item[name]; ok {
			kept[name] = v
		}
	}
	return kept
}

// str is a string attribute's value, or "" when there is none.
func str(v any) string {
	attribute, _ := v.(map[string]any)
	s, _ := attribute["S"].(string)
	return s
}

// supported are the parameters the table heeds, or that change nothing here.
var supported = map[string][]string{
	"GetItem":            {"Key", "ProjectionExpression", "ConsistentRead"},
	"BatchGetItem":       {"RequestItems"},
	"PutItem":            {"Item", "ConditionExpression", "ReturnValuesOnConditionCheckFailure"},
	"UpdateItem":         {"Key", "ConditionExpression", "UpdateExpression"},
	"DeleteItem":         {"Key", "ConditionExpression"},
	"Query":              {"IndexName", "KeyConditionExpression", "FilterExpression", "ProjectionExpression", "ConsistentRead", "ExclusiveStartKey"},
	"TransactWriteItems": {"TransactItems", "ClientRequestToken"},
	"BatchWriteItem":     {"RequestItems"},
}

// Respond serves the table's operations, for New. It refuses parameters it
// does not support, as ignoring one would give wrong answers and units.
func (t *Table) Respond(op string, body map[string]any) (int, any) {
	t.mu.Lock()
	defer t.mu.Unlock()

	names, _ := body["ExpressionAttributeNames"].(map[string]any)
	values, _ := body["ExpressionAttributeValues"].(map[string]any)
	conditionFailed := map[string]any{"__type": "ConditionalCheckFailedException", "message": "The conditional request failed"}

	for parameter := range body {
		if !slices.Contains(supported[op], parameter) && !slices.Contains([]string{"TableName", "ExpressionAttributeNames", "ExpressionAttributeValues"}, parameter) {
			return 400, map[string]any{"__type": "ValidationException", "message": "awsfake does not support " + op + " with " + parameter}
		}
	}

	switch op {
	case "GetItem":
		item := t.get(body["Key"].(map[string]any))
		t.countRead(size(item), body["ConsistentRead"])
		if item == nil {
			return 200, map[string]any{}
		}
		return 200, map[string]any{"Item": project(item, body["ProjectionExpression"], names)}

	case "BatchGetItem":
		responses := map[string]any{}
		for table, raw := range body["RequestItems"].(map[string]any) {
			request := raw.(map[string]any)
			n, _ := request["ExpressionAttributeNames"].(map[string]any)
			if len(request["Keys"].([]any)) > batchGetLimit {
				return 400, map[string]any{"__type": "ValidationException", "message": "Too many items requested for the BatchGetItem call"}
			}
			found := []any{}
			for _, key := range request["Keys"].([]any) {
				item := t.get(key.(map[string]any))
				t.countRead(size(item), request["ConsistentRead"])
				if item != nil {
					found = append(found, project(item, request["ProjectionExpression"], n))
				}
			}
			responses[table] = found
		}
		return 200, map[string]any{"Responses": responses, "UnprocessedKeys": map[string]any{}}

	case "PutItem", "UpdateItem", "DeleteItem":
		w := write{op: strings.TrimSuffix(op, "Item"), body: body}
		after, err := t.outcome(w)
		if err != nil {
			return 400, map[string]any{"__type": "ValidationException", "message": err.Error()}
		}
		t.countWrite(w, after, 1)
		if !t.holds(w) {
			if body["ReturnValuesOnConditionCheckFailure"] == "ALL_OLD" {
				conditionFailed["Item"] = t.get(w.target())
			}
			return 400, conditionFailed
		}
		t.store(w, after)
		return 200, map[string]any{}

	case "Query":
		var candidates []map[string]any
		if body["IndexName"] == nil {
			candidates = t.loaded(partitionKey("PK", body["KeyConditionExpression"], names, values)).sorted()
		} else {
			candidates = t.index(partitionKey("Member", body["KeyConditionExpression"], names, values))
		}
		start, _ := body["ExclusiveStartKey"].(map[string]any)
		answer := map[string]any{}
		out := []any{}
		read, scanned := 0, 0
		var last map[string]any
		for _, item := range candidates {
			if start != nil && indexKey(item) <= indexKey(start) || !eval(item, body["KeyConditionExpression"], names, values) {
				continue
			}
			if read+size(item) > pageSize {
				answer["LastEvaluatedKey"] = project(last, "PK, SK, Member", nil)
				break
			}
			last = item
			read += size(item)
			scanned++
			if eval(item, body["FilterExpression"], names, values) {
				out = append(out, project(item, body["ProjectionExpression"], names))
			}
		}
		t.countRead(read, body["ConsistentRead"])
		answer["Items"], answer["Count"], answer["ScannedCount"] = out, len(out), scanned
		return 200, answer

	case "TransactWriteItems":
		var writes []write
		for _, raw := range body["TransactItems"].([]any) {
			for kind, b := range raw.(map[string]any) {
				writes = append(writes, write{op: kind, body: b.(map[string]any)})
			}
		}
		outcomes := make([]map[string]any, len(writes))
		targets := map[string]bool{}
		for i, w := range writes {
			if targets[indexKey(w.target())] {
				return 400, map[string]any{"__type": "ValidationException", "message": "Transaction request cannot include multiple operations on one item"}
			}
			targets[indexKey(w.target())] = true
			var err error
			if outcomes[i], err = t.outcome(w); err != nil {
				return 400, map[string]any{"__type": "ValidationException", "message": err.Error()}
			}
		}
		reasons := make([]any, len(writes))
		failed := false
		for i, w := range writes {
			t.countWrite(w, outcomes[i], 2)
			code := "None"
			if !t.holds(w) {
				code, failed = "ConditionalCheckFailed", true
			}
			reasons[i] = map[string]any{"Code": code}
		}
		if failed {
			return 400, map[string]any{
				"__type":              "TransactionCanceledException",
				"Message":             "Transaction cancelled",
				"CancellationReasons": reasons,
			}
		}
		for i, w := range writes {
			t.store(w, outcomes[i])
		}
		return 200, map[string]any{}

	case "BatchWriteItem":
		for _, requests := range body["RequestItems"].(map[string]any) {
			for _, raw := range requests.([]any) {
				for kind, b := range raw.(map[string]any) {
					w := write{op: strings.TrimSuffix(kind, "Request"), body: b.(map[string]any)}
					after, _ := t.outcome(w) // only an update can fail
					t.countWrite(w, after, 1)
					t.store(w, after)
				}
			}
		}
		return 200, map[string]any{"UnprocessedItems": map[string]any{}}
	}
	return 400, map[string]any{"__type": "UnknownOperationException", "message": op}
}

// write is one Put, Update, Delete or ConditionCheck, alone or in a
// transaction.
type write struct {
	op   string
	body map[string]any
}

// target is the key of the item it writes, or for a Put the item itself.
func (w write) target() map[string]any {
	if w.op == "Put" {
		return w.body["Item"].(map[string]any)
	}
	return w.body["Key"].(map[string]any)
}

func (w write) expressions() (names, values map[string]any) {
	names, _ = w.body["ExpressionAttributeNames"].(map[string]any)
	values, _ = w.body["ExpressionAttributeValues"].(map[string]any)
	return names, values
}

// holds says whether the write's condition is met.
func (t *Table) holds(w write) bool {
	names, values := w.expressions()
	return eval(t.get(w.target()), w.body["ConditionExpression"], names, values)
}

var setClause = regexp.MustCompile(`^\s*(\S+)\s*=\s*(\S+)\s*$`)

// outcome is the item as the write would leave it, or nil when deleted.
func (t *Table) outcome(w write) (map[string]any, error) {
	before := t.get(w.target())
	switch w.op {
	case "Put":
		return w.target(), nil
	case "Delete":
		return nil, nil
	case "Update":
		names, values := w.expressions()
		after := map[string]any{}
		maps.Copy(after, before)
		maps.Copy(after, w.target())
		update, _ := w.body["UpdateExpression"].(string)
		update = strings.TrimSpace(update)
		if !strings.HasPrefix(update, "SET ") {
			return nil, fmt.Errorf("unsupported update %q", update)
		}
		update, removed, _ := strings.Cut(update, " REMOVE ")
		if removed != "" {
			delete(after, resolve(strings.TrimSpace(removed), names))
		}
		update, add, _ := strings.Cut(update, " ADD ")
		if name, value, ok := strings.Cut(strings.TrimSpace(add), " "); ok {
			name = resolve(name, names)
			sum := number(before[name]) + number(values[value])
			after[name] = map[string]any{"N": strconv.FormatFloat(sum, 'f', -1, 64)}
		}
		for _, clause := range strings.Split(strings.TrimPrefix(update, "SET "), ",") {
			m := setClause.FindStringSubmatch(clause)
			if m == nil {
				return nil, fmt.Errorf("unsupported update %q", update)
			}
			after[resolve(m[1], names)] = values[m[2]]
		}
		return after, nil
	}
	return before, nil
}

func (t *Table) store(w write, after map[string]any) {
	switch w.op {
	case "Put", "Update":
		t.put(after)
	case "Delete":
		t.remove(w.target())
	}
}

// countWrite counts a write by the larger of the item before and after it, as
// many times over as factor: a transaction uses double. DynamoDB charges the
// same for a write whose condition is not met, and for every write of a
// transaction that is cancelled:
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/read-write-operations.html
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/transaction-apis.html
func (t *Table) countWrite(w write, after map[string]any, factor float64) {
	larger := max(size(t.get(w.target())), size(after))
	t.writeUnits += factor * float64(max(1, (larger+writeUnitSize-1)/writeUnitSize))
}

// partitionKey is the value a key condition gives to the attribute key.
func partitionKey(key string, cond any, names, values map[string]any) string {
	s, _ := cond.(string)
	for _, part := range splitAnd(s) {
		m := equals.FindStringSubmatch(strings.Trim(part, "() "))
		if m != nil && resolve(m[1], names) == key {
			return str(values[m[2]])
		}
	}
	panic(fmt.Sprintf("awsfake: no partition key in %q", s))
}

// number is the value of a number attribute, or 0 when there is none.
func number(v any) float64 {
	attribute, _ := v.(map[string]any)
	s, _ := attribute["N"].(string)
	n, _ := strconv.ParseFloat(s, 64)
	return n
}

func resolve(name string, names map[string]any) string {
	if strings.HasPrefix(name, "#") {
		return names[name].(string)
	}
	return name
}

var (
	exists     = regexp.MustCompile(`^attribute_(not_)?exists\s*\(\s*(\S+?)\s*\)$`)
	equals     = regexp.MustCompile(`^(\S+)\s*=\s*(:\S+)$`)
	less       = regexp.MustCompile(`^(\S+)\s*(<=?)\s*(:\S+)$`)
	beginsWith = regexp.MustCompile(`^begins_with\s*\(\s*(\S+?)\s*,\s*(:\S+?)\s*\)$`)
)

// eval says whether item (nil when there is none) meets a condition, key
// condition or filter. No expression always holds.
func eval(item map[string]any, expr any, names, values map[string]any) bool {
	s, _ := expr.(string)
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	if parts := split(s, " OR "); len(parts) > 1 {
		return slices.ContainsFunc(parts, func(part string) bool { return eval(item, part, names, values) })
	}
	if parts := splitAnd(s); len(parts) > 1 {
		for _, part := range parts {
			if !eval(item, part, names, values) {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && closes(s) == len(s)-1 {
		return eval(item, s[1:len(s)-1], names, values)
	}
	if m := exists.FindStringSubmatch(s); m != nil {
		_, ok := item[resolve(m[2], names)]
		return ok == (m[1] == "")
	}
	if m := equals.FindStringSubmatch(s); m != nil {
		v, ok := item[resolve(m[1], names)]
		return ok && reflect.DeepEqual(v, values[m[2]])
	}
	if m := less.FindStringSubmatch(s); m != nil {
		v, ok := item[resolve(m[1], names)]
		a, b := number(v), number(values[m[3]])
		return ok && (a < b || a == b && m[2] == "<=")
	}
	if m := beginsWith.FindStringSubmatch(s); m != nil {
		return strings.HasPrefix(str(item[resolve(m[1], names)]), str(values[m[2]]))
	}
	panic(fmt.Sprintf("awsfake: unsupported expression %q", s))
}

// closes is the index of the parenthesis closing the one s starts with.
func closes(s string) int {
	depth := 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// splitAnd splits s at the ANDs outside parentheses.
func splitAnd(s string) []string { return split(s, " AND ") }

// split splits s at each separator outside parentheses.
func split(s, separator string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 && strings.HasPrefix(s[i:], separator) {
			parts = append(parts, s[start:i])
			start = i + len(separator)
		}
	}
	return append(parts, s[start:])
}
