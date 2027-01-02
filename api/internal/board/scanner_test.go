package board

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// FuzzDecodePage compares decodePage with encoding/json on every text that has
// the form of a DynamoDB answer, and requires that no other text makes it
// panic.
func FuzzDecodePage(f *testing.F) {
	for _, seed := range []string{
		`{"Count":2,"Items":[{"SK":{"S":"META"},"Name":{"S":"Board"}},{"SK":{"S":"TASK#c#t"},"Order":{"N":"1000.5"}}],"ScannedCount":2}`,
		"{ \"Items\" : [ { \"SK\" : { \"S\" : \"META\" } } ] ,\n\"LastEvaluatedKey\":{\"PK\":{\"S\":\"b1\"},\"SK\":{\"S\":\"TASK#1\"}}}",
		`{"Items":[{"Name":{"S":"a \"quote\", a \\ and \u00e9 \ud83c\udf89\n"},"Description":{"S":"ends in \\"}}]}`,
		`{"Items":[{"Favorite":{"BOOL":true},"Tags":{"L":[{"S":"x"},{"M":{"k":{"N":"-1e3"}}},{"NULL":true}]},"Order":{"N":"-7"},"ID":{"S":""}}]}`,
		`{"Items":[{"Name":{"S":"\/\b\f\r\t\"\\\"\u0022\u005C\u0000"},"Status":{"S":"\ud83c \ud83c\u0041 \udf89\ud83c\ud83c\udf89 \ud83c\n"}}]}`,
		`{"Items":[{"Name":{"S":"\x"}}]}`, `{"Items":[{"Name":{"S":"\u12"}}]}`, `{"Items":[{"Name":{"S":"\u+123"}}]}`, `{"Items":[{"Name":{"S":"\ud83c\u12`, `{"Items":[{"Name":{"S":"\"`,
		`{"Items":[]}`, `{}`, `{"Items":[{"SK":{"S":"META"}`, `{"Items":[{"Order":{"N":"x"}}]}`, `{"Items":[{"SK":{"S":"\`, `[`, ``,
		`{"ItemS":[{}]}`, `{"Items":null}`, `{"Items":[{"SK":{"S":null}}]}`, `{"Items":[{}],"Items":[{}]}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		page, err := decodePage(text)
		got, lastKey := page.items, page.lastKey

		if !utf8.ValidString(text) || !json.Valid([]byte(text)) {
			return
		}
		answer := parse(json.NewDecoder(strings.NewReader(text)))
		if !answerForm(answer) {
			return
		}
		root := answer.(map[string]any)
		value := func(item any, name, kind string) string {
			attribute, _ := item.(map[string]any)[name].(map[string]any)
			s, _ := attribute[kind].(string)
			return s
		}
		var want []storedItem
		items, _ := root["Items"].([]any)
		for _, stored := range items {
			item := storedItem{
				SK: value(stored, "SK", "S"), ID: value(stored, "ID", "S"), Owner: value(stored, "Owner", "S"),
				Name: value(stored, "Name", "S"), Description: value(stored, "Description", "S"), Member: value(stored, "Member", "S"),
				Email: value(stored, "Email", "S"), CardID: value(stored, "CardID", "S"), Status: value(stored, "Status", "S"),
			}
			if order := value(stored, "Order", "N"); order != "" {
				number, invalid := strconv.ParseFloat(order, 64)
				if invalid != nil {
					if err == nil {
						t.Errorf("accepted the number %q", order)
					}
					return
				}
				item.Order = number
			}
			want = append(want, item)
		}
		if err != nil {
			t.Fatalf("refused %q: %v", text, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("items of %q\n got %+v\nwant %+v", text, got, want)
		}
		wantKey, _ := root["LastEvaluatedKey"].(map[string]any)
		if len(lastKey) != len(wantKey) {
			t.Errorf("last key of %q: got %v, want %v", text, lastKey, wantKey)
		}
		for name := range wantKey {
			if key, ok := lastKey[name].(*types.AttributeValueMemberS); !ok || key.Value != value(wantKey, name, "S") {
				t.Errorf("last key of %q: got %v, want %v", text, lastKey, wantKey)
			}
		}
	})
}

// repeated stands for an object that names a member twice, which DynamoDB
// never sends and decoders may read differently.
type repeated struct{}

// parse reads one value with encoding/json's tokens. Unmarshal won't do: it
// ignores the case of names, where DynamoDB's attributes differ by it.
func parse(d *json.Decoder) any {
	token, err := d.Token()
	if err != nil {
		return repeated{} // nested deeper than encoding/json reads
	}
	switch token {
	case json.Delim('{'):
		object, twice := map[string]any{}, false
		for d.More() {
			name, err := d.Token()
			if err != nil {
				return repeated{}
			}
			_, seen := object[name.(string)]
			twice = twice || seen
			object[name.(string)] = parse(d)
		}
		d.Token()
		if twice {
			return repeated{}
		}
		return object
	case json.Delim('['):
		list := []any{}
		for d.More() {
			list = append(list, parse(d))
		}
		d.Token()
		return list
	}
	return token
}

// answerForm says whether everything decodePage reads has the type DynamoDB
// gives it. It may refuse any other text, such as one with a null.
func answerForm(answer any) bool {
	root, ok := answer.(map[string]any)
	if !ok {
		return false
	}
	attributes := func(v any, kinds map[string]string) bool {
		item, ok := v.(map[string]any)
		if !ok {
			return false
		}
		for name, v := range item {
			kind, read := kinds[name]
			if kinds == nil {
				kind, read = "S", true
			}
			if !read {
				continue
			}
			attribute, ok := v.(map[string]any)
			if !ok {
				return false
			}
			if v, ok := attribute[kind]; ok {
				if _, ok := v.(string); !ok {
					return false
				}
			}
		}
		return true
	}
	if items, ok := root["Items"]; ok {
		list, ok := items.([]any)
		if !ok {
			return false
		}
		for _, item := range list {
			if !attributes(item, map[string]string{
				"SK": "S", "ID": "S", "Owner": "S", "Name": "S", "Description": "S",
				"Member": "S", "Email": "S", "CardID": "S", "Status": "S", "Order": "N",
			}) {
				return false
			}
		}
	}
	key, ok := root["LastEvaluatedKey"]
	return !ok || attributes(key, nil)
}

// Most descriptions have line breaks and quotation marks in them.
func BenchmarkEscapedText(b *testing.B) {
	text := `"` + strings.Repeat(`A line of a description with \"a quotation\" in it.\n`, 12) + `"`
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		s := scanner{text: text}
		if s.string(); s.err != nil {
			b.Fatal(s.err)
		}
	}
}
