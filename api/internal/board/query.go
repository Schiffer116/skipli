package board

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// storedItem is an item of a board's partition, of any kind: each kind leaves
// the attributes of the others empty. An attribute that is new to boards must be
// added here and to scanner.item, or it reads as empty.
type storedItem struct {
	SK, ID, Owner, Name, Description, Member, Email, CardID, Status string
	Order                                                           float64
}

// queryPage is what is read of a Query's answer.
type queryPage struct {
	items []storedItem
	// lastKey is where the next page continues, or nil after the last one.
	lastKey map[string]types.AttributeValue
}

func decodePage(answer string) (page queryPage, err error) {
	s := scanner{text: answer}
	s.object(func(name string) {
		switch name {
		case "Items":
			s.list('[', ']', func() {
				page.items = append(page.items, storedItem{})
				if err := s.item(&page.items[len(page.items)-1]); err != nil {
					s.fail()
				}
			})
		case "LastEvaluatedKey":
			page.lastKey = map[string]types.AttributeValue{}
			s.object(func(name string) {
				page.lastKey[name] = &types.AttributeValueMemberS{Value: s.attribute("S")}
			})
		default:
			s.skip()
		}
	})
	return page, s.err
}

func (s *scanner) item(item *storedItem) (err error) {
	s.object(func(name string) {
		switch name {
		case "SK":
			item.SK = s.attribute("S")
		case "ID":
			item.ID = s.attribute("S")
		case "Owner":
			item.Owner = s.attribute("S")
		case "Name":
			item.Name = s.attribute("S")
		case "Description":
			item.Description = s.attribute("S")
		case "Member":
			item.Member = s.attribute("S")
		case "Email":
			item.Email = s.attribute("S")
		case "CardID":
			item.CardID = s.attribute("S")
		case "Status":
			item.Status = s.attribute("S")
		case "Order":
			if order := s.attribute("N"); order != "" {
				item.Order, err = strconv.ParseFloat(order, 64)
			}
		default:
			s.skip()
		}
	})
	return err
}

// itemDecoder takes the place of the SDK's decoder for one Query. The SDK
// turns an answer into generic maps, then into attribute values, which then
// have to be turned into structs. That was the largest part of the processor
// time of opening a board; this decodes the items once.
type itemDecoder struct {
	sdk   middleware.DeserializeMiddleware
	items []storedItem // of the latest page
}

const sdkDecoder = "OperationDeserializer"

// use is an option for one call of the DynamoDB client.
func (d *itemDecoder) use(o *dynamodb.Options) {
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) (err error) {
		d.sdk, err = stack.Deserialize.Swap(sdkDecoder, d)
		return err
	})
}

func (d *itemDecoder) ID() string { return sdkDecoder }

func (d *itemDecoder) HandleDeserialize(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (middleware.DeserializeOutput, middleware.Metadata, error) {
	out, metadata, err := next.HandleDeserialize(ctx, in)
	if err != nil {
		return out, metadata, err
	}
	response, ok := out.RawResponse.(*smithyhttp.Response)
	if !ok {
		return out, metadata, &smithy.DeserializationError{Err: fmt.Errorf("unknown transport type %T", out.RawResponse)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// The SDK makes its typed errors, which it also retries by.
		return d.sdk.HandleDeserialize(ctx, in, received{out, metadata})
	}
	defer func() { smithyhttp.CloseResponseBody(ctx, response, false, err) }()

	var answer strings.Builder
	answer.Grow(int(max(0, response.ContentLength)))
	if _, err = io.Copy(&answer, response.Body); err != nil {
		return out, metadata, &smithy.DeserializationError{Err: fmt.Errorf("failed to read response body, %w", err)}
	}
	page, err := decodePage(answer.String())
	if err != nil {
		return out, metadata, &smithy.DeserializationError{Err: fmt.Errorf("failed to decode response body, %w", err)}
	}
	d.items = page.items
	// The paginator continues from the key.
	out.Result = &dynamodb.QueryOutput{LastEvaluatedKey: page.lastKey}
	return out, metadata, nil
}

// received hands the SDK's decoder an answer that has already arrived.
type received struct {
	out      middleware.DeserializeOutput
	metadata middleware.Metadata
}

func (r received) HandleDeserialize(context.Context, middleware.DeserializeInput) (middleware.DeserializeOutput, middleware.Metadata, error) {
	return r.out, r.metadata, nil
}
