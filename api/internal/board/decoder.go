package board

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Decoder says what decodes DynamoDB's answer when a board is opened.
type Decoder string

const (
	// DirectDecoder is this package's own, itemDecoder.
	DirectDecoder Decoder = "direct"
	// SDKDecoder is the AWS SDK's, for several times the processor time. It is
	// the way back if the other goes wrong, so it must use no part of it.
	SDKDecoder Decoder = "sdk"
)

// ParseDecoder reads a setting. Nothing means DirectDecoder.
func ParseDecoder(setting string) (Decoder, error) {
	switch decoder := Decoder(setting); decoder {
	case "":
		return DirectDecoder, nil
	case DirectDecoder, SDKDecoder:
		return decoder, nil
	}
	return "", fmt.Errorf("unknown board decoder %q: want %q or %q", setting, DirectDecoder, SDKDecoder)
}

// nextPage reads the next page of a board's items.
func (d Decoder) nextPage(ctx context.Context, pages *dynamodb.QueryPaginator) (items []storedItem, err error) {
	if d == SDKDecoder {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		err = attributevalue.UnmarshalListOfMaps(page.Items, &items)
		return items, err
	}
	var direct itemDecoder
	_, err = pages.NextPage(ctx, direct.use)
	return direct.items, err
}
