// Package invitation mails people who were invited to a board. They are members
// already, so the mail only tells them, and nothing depends on it.
package invitation

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	sestypes "github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/profile"
)

const (
	// Cooldown is how long an address gets no second invitation mail.
	Cooldown = time.Hour
	// DailyLimit is how many invitation mails one inbox causes in a day (UTC),
	// whichever of its addresses invite.
	DailyLimit = 20
	// AppDailyLimit is how many the whole app sends in a day, as someone with a
	// domain of their own has any number of inboxes. Complaints about them would
	// hurt the sender that the sign-in codes come from.
	AppDailyLimit = 500

	// sendLimit bounds all that Send does. The Lambda is stopped after 3 s, which
	// the request has used some of, and answerReserve is left to answer it.
	sendLimit     = 1200 * time.Millisecond
	answerReserve = 300 * time.Millisecond
	// cancelLimit bounds giving back what a mail that wasn't tried was counted for.
	cancelLimit = 100 * time.Millisecond
)

// Mailer sends the mails. A nil one sends none.
type Mailer struct {
	ses      *sesv2.Client
	db       *dynamodb.Client
	table    string
	sender   string
	app      string
	cooldown *auth.Cooldown
	limit    time.Duration
}

// NewMailer sends from sender, such as "Skipli <no-reply@example.com>", with
// links to the app at the address app. Without both there is no Mailer.
func NewMailer(ses *sesv2.Client, db *dynamodb.Client, table, sender, app string) *Mailer {
	if sender == "" || app == "" {
		return nil
	}
	return &Mailer{
		ses: ses, db: db, table: table, sender: sender, app: strings.TrimSuffix(app, "/"),
		cooldown: auth.NewCooldown(db, table, "INVITATION_COOLDOWN", Cooldown),
		limit:    sendLimit,
	}
}

// Connect opens a connection to SES in the background, for a Send that soon
// follows. SES is an ocean away, and opening one takes half of what Send may.
// The channel closes when it is done.
func (m *Mailer) Connect(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if m == nil {
		close(done)
		return done
	}
	options := m.ses.Options()
	endpoint, err := options.EndpointResolverV2.ResolveEndpoint(ctx, sesv2.EndpointParameters{
		Region: aws.String(options.Region), Endpoint: options.BaseEndpoint,
	})
	if err != nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.limit)
		defer cancel()
		// What it answers doesn't matter, only that it did on this connection.
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint.URI.String(), nil)
		if err != nil {
			return
		}
		if res, err := options.HTTPClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	return done
}

// Send mails the person invited to a board, and reports whether it did. It
// doesn't say why not: whoever invites must not learn what others have sent.
func (m *Mailer) Send(ctx context.Context, inviter auth.User, boardID, to string) bool {
	if m == nil {
		return false
	}
	limit := m.limit
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)-answerReserve)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	if err := m.send(ctx, inviter, boardID, to); err != nil {
		log.Printf("invitation mail not sent: %s", reason(err))
		return false
	}
	return true
}

var (
	errNoBoard  = errors.New("the board is gone")
	errCooldown = errors.New("the address was mailed recently")
	errDaily    = errors.New("the inviter reached the daily limit")
	errAppDaily = errors.New("the app reached the daily limit")
)

func (m *Mailer) send(ctx context.Context, inviter auth.User, boardID, to string) error {
	inviterName, boardName, err := m.names(ctx, inviter, boardID)
	if err != nil {
		return err
	}

	started, _, err := m.cooldown.Start(ctx, to)
	if err != nil {
		return err
	}
	if !started {
		return errCooldown
	}
	if err := m.countToday(ctx, inviter.Email); err != nil {
		// Only a mail that is tried counts.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelLimit)
		defer cancel()
		if cancelErr := m.cooldown.Cancel(ctx, to); cancelErr != nil {
			log.Printf("failed to cancel invitation cooldown: %s", reason(cancelErr))
		}
		return err
	}

	text := func(s string) *sestypes.Content {
		return &sestypes.Content{Data: aws.String(s), Charset: aws.String("UTF-8")}
	}
	subject, body := compose(inviterName, inviter.Email, boardName, m.app+"/boards/"+boardID, to)
	_, err = m.ses.SendEmail(ctx, &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(m.sender),
		Destination:      &sestypes.Destination{ToAddresses: []string{to}},
		Content: &sestypes.EmailContent{Simple: &sestypes.Message{
			Subject: text(subject),
			Body:    &sestypes.Body{Text: text(body)},
		}},
	}, func(o *sesv2.Options) {
		// SES may have taken a mail whose answer was lost: another attempt would
		// send it twice.
		o.RetryMaxAttempts = 1
	})
	return err
}

// names reads what the inviter and the board are called.
func (m *Mailer) names(ctx context.Context, inviter auth.User, boardID string) (inviterName, boardName string, err error) {
	out, err := m.db.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
		RequestItems: map[string]types.KeysAndAttributes{m.table: {Keys: []map[string]types.AttributeValue{
			access.Key(boardID, "META"), profile.Key(inviter.ID),
		}}},
	})
	if err != nil {
		return "", "", err
	}
	var items []struct{ SK, Name string }
	if err := attributevalue.UnmarshalListOfMaps(out.Responses[m.table], &items); err != nil {
		return "", "", err
	}
	inviterName = profile.DefaultName(inviter.Email)
	found := false
	for _, item := range items {
		if item.SK == "META" {
			boardName, found = item.Name, true
		} else if item.Name != "" {
			inviterName = item.Name
		}
	}
	if !found {
		return "", "", errNoBoard
	}
	return inviterName, boardName, nil
}

// countToday adds a mail to those of today, the inviter's and the app's, unless
// either are as many as a day allows.
func (m *Mailer) countToday(ctx context.Context, inviterEmail string) error {
	now := time.Now().UTC()
	day := now.Format(time.DateOnly)
	inviter := access.Key("EMAIL#"+auth.Inbox(inviterEmail), "INVITATION_MAILS#"+day)
	if err := m.count(ctx, inviter, now, DailyLimit, errDaily); err != nil {
		return err
	}
	// Last, so that someone past their own limit takes nothing of the app's.
	err := m.count(ctx, access.Key("INVITATION_MAILS", day), now, AppDailyLimit, errAppDaily)
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelLimit)
		defer cancel()
		if undoErr := m.add(ctx, inviter, now, -1, DailyLimit+1); undoErr != nil {
			log.Printf("failed to give back an invitation mail: %s", reason(undoErr))
		}
	}
	return err
}

// count adds a mail to the item at key, or answers reached when it has limit.
func (m *Mailer) count(ctx context.Context, key map[string]types.AttributeValue, now time.Time, limit int, reached error) error {
	err := m.add(ctx, key, now, 1, limit)
	var refused *types.ConditionalCheckFailedException
	if errors.As(err, &refused) {
		return reached
	}
	return err
}

// add changes the mails counted at key, if they are fewer than limit. The check
// and the change are one write, so mails at the same time can't pass it.
func (m *Mailer) add(ctx context.Context, key map[string]types.AttributeValue, now time.Time, mails, limit int) error {
	_, err := m.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(m.table),
		Key:                 key,
		UpdateExpression:    aws.String("SET ExpiresAt = :expires ADD Mails :mails"),
		ConditionExpression: aws.String("attribute_not_exists(Mails) OR Mails < :limit"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":expires": &types.AttributeValueMemberN{Value: strconv.FormatInt(now.Add(24*time.Hour).Unix(), 10)},
			":mails":   &types.AttributeValueMemberN{Value: strconv.Itoa(mails)},
			":limit":   &types.AttributeValueMemberN{Value: strconv.Itoa(limit)},
		},
	})
	return err
}

// reason is an error for the log without what AWS says about it, which can name
// an address.
func reason(err error) string {
	var api smithy.APIError
	switch {
	case errors.Is(err, errNoBoard), errors.Is(err, errCooldown), errors.Is(err, errDaily), errors.Is(err, errAppDaily):
		return err.Error()
	case errors.As(err, &api):
		return api.ErrorCode()
	case errors.Is(err, context.DeadlineExceeded):
		return "out of time"
	case errors.Is(err, context.Canceled):
		return "the request was cancelled"
	}
	return fmt.Sprintf("%T", err)
}
