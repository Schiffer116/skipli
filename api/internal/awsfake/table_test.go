package awsfake

import (
	"reflect"
	"strings"
	"testing"
)

func s(v string) map[string]any { return map[string]any{"S": v} }

func newTestTable() *Table {
	table := NewTable()
	table.Put(map[string]any{"PK": s("b1"), "SK": s("MEMBER#u1"), "Member": s("u1"), "Email": s("u1@example.com")})
	table.Put(map[string]any{"PK": s("b1"), "SK": s("TASK#1"), "Description": s(strings.Repeat("d", 5000))})
	table.Put(map[string]any{"PK": s("b2"), "SK": s("MEMBER#u2"), "Member": s("u2")})
	return table
}

func TestTableAnswers(t *testing.T) {
	for _, tc := range []struct {
		name        string
		op          string
		body        map[string]any
		want        any
		read, write float64
	}{
		{"projected item", "GetItem",
			map[string]any{"Key": map[string]any{"PK": s("b1"), "SK": s("TASK#1")}, "ProjectionExpression": "PK"},
			map[string]any{"Item": map[string]any{"PK": s("b1")}}, 1, 0},
		{"missing item, read consistently", "GetItem",
			map[string]any{"Key": map[string]any{"PK": s("b1"), "SK": s("none")}, "ConsistentRead": true},
			map[string]any{}, 1, 0},
		{"partition", "Query",
			map[string]any{
				"KeyConditionExpression":    "(#0 = :0) AND (begins_with (#1, :1))",
				"ProjectionExpression":      "#1",
				"ExpressionAttributeNames":  map[string]any{"#0": "PK", "#1": "SK"},
				"ExpressionAttributeValues": map[string]any{":0": s("b1"), ":1": s("TASK#")},
			},
			map[string]any{"Items": []any{map[string]any{"SK": s("TASK#1")}}, "Count": 1, "ScannedCount": 1}, 1, 0},
		{"index", "Query",
			map[string]any{
				"IndexName":                 "Member",
				"KeyConditionExpression":    "Member = :0",
				"ExpressionAttributeValues": map[string]any{":0": s("u1")},
			},
			map[string]any{"Items": []any{map[string]any{"PK": s("b1"), "SK": s("MEMBER#u1"), "Member": s("u1")}}, "Count": 1, "ScannedCount": 1}, 0.5, 0},
		{"batch", "BatchGetItem",
			map[string]any{"RequestItems": map[string]any{"T": map[string]any{"Keys": []any{
				map[string]any{"PK": s("b2"), "SK": s("MEMBER#u2")}, map[string]any{"PK": s("b2"), "SK": s("none")},
			}}}},
			map[string]any{"Responses": map[string]any{"T": []any{map[string]any{"PK": s("b2"), "SK": s("MEMBER#u2"), "Member": s("u2")}}}, "UnprocessedKeys": map[string]any{}}, 1, 0},
		{"write, by the larger size", "UpdateItem",
			map[string]any{
				"Key":                       map[string]any{"PK": s("b1"), "SK": s("TASK#1")},
				"UpdateExpression":          "SET Description = :d",
				"ExpressionAttributeValues": map[string]any{":d": s("short")},
			},
			map[string]any{}, 0, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := newTestTable()
			status, got := table.Respond(tc.op, tc.body)
			if status != 200 || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("answered %d %v, want %v", status, got, tc.want)
			}
			if read, write := table.Units(); read != tc.read || write != tc.write {
				t.Errorf("used %v read and %v write units, want %v and %v", read, write, tc.read, tc.write)
			}
		})
	}
}

func TestTablePages(t *testing.T) {
	table := NewTable()
	table.PutLater("b", func() []map[string]any {
		var items []map[string]any
		for _, sk := range []string{"3", "1", "4", "2"} {
			items = append(items, map[string]any{"PK": s("b"), "SK": s(sk), "Text": s(strings.Repeat("t", 400_000))})
		}
		return items
	})
	query := map[string]any{
		"KeyConditionExpression":    "PK = :0",
		"ProjectionExpression":      "SK",
		"ExpressionAttributeValues": map[string]any{":0": s("b")},
	}
	for _, want := range []map[string]any{
		{"Items": []any{map[string]any{"SK": s("1")}, map[string]any{"SK": s("2")}}, "Count": 2, "ScannedCount": 2, "LastEvaluatedKey": map[string]any{"PK": s("b"), "SK": s("2")}},
		{"Items": []any{map[string]any{"SK": s("3")}, map[string]any{"SK": s("4")}}, "Count": 2, "ScannedCount": 2},
	} {
		_, got := table.Respond("Query", query)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("answered %v, want %v", got, want)
		}
		query["ExclusiveStartKey"] = want["LastEvaluatedKey"]
	}
}

func TestTableIndexFollowsWrites(t *testing.T) {
	table := newTestTable()
	key := map[string]any{"PK": s("b1"), "SK": s("MEMBER#u1")}
	table.Respond("PutItem", map[string]any{"Item": map[string]any{"PK": s("b3"), "SK": s("MEMBER#u1"), "Member": s("u1")}})
	table.Respond("DeleteItem", map[string]any{"Key": key})
	_, got := table.Respond("Query", map[string]any{
		"IndexName":                 "Member",
		"KeyConditionExpression":    "Member = :0",
		"ProjectionExpression":      "PK",
		"ExpressionAttributeValues": map[string]any{":0": s("u1")},
	})
	want := map[string]any{"Items": []any{map[string]any{"PK": s("b3")}}, "Count": 1, "ScannedCount": 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answered %v, want %v", got, want)
	}
}

func TestTableLimitsBatchGetItem(t *testing.T) {
	keys := make([]any, batchGetLimit+1)
	for i := range keys {
		keys[i] = map[string]any{"PK": s("b1"), "SK": s(strings.Repeat("k", i))}
	}
	if status, _ := newTestTable().Respond("BatchGetItem", map[string]any{"RequestItems": map[string]any{"T": map[string]any{"Keys": keys}}}); status != 400 {
		t.Errorf("answered %d to too many keys", status)
	}
}

func TestTableRefusesWhatItIgnores(t *testing.T) {
	for _, parameter := range []string{"Limit", "Select", "ScanIndexForward"} {
		status, _ := newTestTable().Respond("Query", map[string]any{
			"KeyConditionExpression":    "PK = :0",
			"ExpressionAttributeValues": map[string]any{":0": s("b1")},
			parameter:                   1,
		})
		if status != 400 {
			t.Errorf("answered %d to a Query with %s", status, parameter)
		}
	}
}
