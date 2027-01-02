// Package access decides whether someone may open a board, for both the
// HTTP API and the realtime API.
package access

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Check answers 200 for a member of the board, 403 for anyone else, and 404
// when the board doesn't exist.
func Check(ctx context.Context, db *dynamodb.Client, table, boardID, userID string) (int, error) {
	return check(ctx, db, table, boardID, userID, false)
}

// CheckNow is Check by what the table has at this moment, like IsMember.
func CheckNow(ctx context.Context, db *dynamodb.Client, table, boardID, userID string) (int, error) {
	return check(ctx, db, table, boardID, userID, true)
}

func check(ctx context.Context, db *dynamodb.Client, table, boardID, userID string, consistent bool) (int, error) {
	member, err := exists(ctx, db, table, boardID, "MEMBER#"+userID, consistent)
	if err != nil {
		return 0, err
	}
	if member {
		return http.StatusOK, nil
	}
	return missing(ctx, db, table, boardID, consistent)
}

// missing is the answer for someone who isn't a member: 403, or 404 when the
// board doesn't exist. Members are deleted along with their board, so this
// read only happens for callers who are about to be turned away.
func missing(ctx context.Context, db *dynamodb.Client, table, boardID string, consistent bool) (int, error) {
	found, err := exists(ctx, db, table, boardID, "META", consistent)
	if err != nil {
		return 0, err
	}
	if !found {
		return http.StatusNotFound, nil
	}
	return http.StatusForbidden, nil
}

// IsMember says whether someone is a member of the board at this moment. Check
// may miss a change of the last moment, for half the read units.
func IsMember(ctx context.Context, db *dynamodb.Client, table, boardID, userID string) (bool, error) {
	return exists(ctx, db, table, boardID, "MEMBER#"+userID, true)
}

func exists(ctx context.Context, db *dynamodb.Client, table, pk, sk string, consistent bool) (bool, error) {
	out, err := db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:            aws.String(table),
		Key:                  Key(pk, sk),
		ProjectionExpression: aws.String("PK"),
		ConsistentRead:       aws.Bool(consistent),
	})
	if err != nil {
		return false, err
	}
	return out.Item != nil, nil
}

func Key(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: pk},
		"SK": &types.AttributeValueMemberS{Value: sk},
	}
}
