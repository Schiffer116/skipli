package auth

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// SendCooldown is how long an address must wait between sign-in emails.
const SendCooldown = time.Minute

// Cooldown records when each inbox was last sent one kind of email, as a
// DynamoDB item that the table's TTL eventually removes.
type Cooldown struct {
	db     *dynamodb.Client
	table  string
	name   string
	window time.Duration
}

// NewCooldown is for the kind of email called name, sent once per window.
func NewCooldown(db *dynamodb.Client, table, name string, window time.Duration) *Cooldown {
	return &Cooldown{db: db, table: table, name: name, window: window}
}

// inbox maps a normalized address to the mailbox it delivers to, so aliases of
// one inbox share a cooldown: a "+tag" is dropped for every domain, and Gmail
// also ignores dots and treats googlemail.com as gmail.com.
func inbox(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return email
	}
	local, domain := email[:at], email[at+1:]
	local, _, _ = strings.Cut(local, "+")
	if domain == "gmail.com" || domain == "googlemail.com" {
		local = strings.ReplaceAll(local, ".", "")
		domain = "gmail.com"
	}
	return local + "@" + domain
}

func (c *Cooldown) key(email string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: "EMAIL#" + inbox(email)},
		"SK": &types.AttributeValueMemberS{Value: c.name},
	}
}

// Start begins a cooldown for email. If one is already running it returns
// false and how long remains. TTL deletion lags, so an expired item that still
// exists is treated as absent.
func (c *Cooldown) Start(ctx context.Context, email string) (bool, time.Duration, error) {
	now := time.Now()
	item := c.key(email)
	item["ExpiresAt"] = &types.AttributeValueMemberN{
		Value: strconv.FormatInt(now.Add(c.window).Unix(), 10),
	}

	_, err := c.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           aws.String(c.table),
		Item:                item,
		ConditionExpression: aws.String("attribute_not_exists(PK) OR ExpiresAt <= :now"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":now": &types.AttributeValueMemberN{Value: strconv.FormatInt(now.Unix(), 10)},
		},
		ReturnValuesOnConditionCheckFailure: types.ReturnValuesOnConditionCheckFailureAllOld,
	})
	var running *types.ConditionalCheckFailedException
	if errors.As(err, &running) {
		remaining := c.window
		if v, ok := running.Item["ExpiresAt"].(*types.AttributeValueMemberN); ok {
			if expires, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
				remaining = time.Duration(expires-now.Unix()) * time.Second
			}
		}
		return false, max(remaining, time.Second), nil
	}
	if err != nil {
		return false, 0, err
	}
	return true, 0, nil
}

// Cancel ends a cooldown early, for when the email it guarded was never sent.
func (c *Cooldown) Cancel(ctx context.Context, email string) error {
	_, err := c.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(c.table),
		Key:       c.key(email),
	})
	return err
}
