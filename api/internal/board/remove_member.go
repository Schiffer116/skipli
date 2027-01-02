package board

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
	"github.com/Schiffer116/skipli/api/internal/broadcast"
	"github.com/Schiffer116/skipli/api/internal/requestlog"
)

// removeMember ends someone's membership: the owner can remove anyone else, and
// everyone else only themselves. It can be repeated, which also finishes one
// that failed partway. So it doesn't ask that the caller is still a member, and
// someone who never was may "leave" too, which writes nothing and tells nobody.
func (h *Handler) removeMember(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	boardID, memberID := req.PathValue("id"), req.PathValue("memberId")

	user, ok := auth.UserFromContext(ctx)
	if !ok {
		http.Error(w, "missing user in context", http.StatusInternalServerError)
		return
	}

	meta, err := h.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(h.table),
		Key:       access.Key(boardID, "META"),
	})
	if err != nil {
		requestlog.Error(ctx, "failed to get board", err)
		http.Error(w, "failed to get board", http.StatusInternalServerError)
		return
	}
	owner, ok := meta.Item["Owner"].(*types.AttributeValueMemberS)
	if !ok {
		http.NotFound(w, req)
		return
	}
	if user.ID != owner.Value && user.ID != memberID {
		http.Error(w, "only the owner can remove someone else", http.StatusForbidden)
		return
	}
	if memberID == owner.Value {
		http.Error(w, "the owner can't leave the board, only delete it", http.StatusForbidden)
		return
	}

	disconnectUntil := time.Now().Add(disconnectLimit)
	if end, ok := ctx.Deadline(); ok && end.Add(-answerReserve).Before(disconnectUntil) {
		disconnectUntil = end.Add(-answerReserve)
	}
	// From here on it is finished even if the caller is gone, but in time to answer.
	end, limited := ctx.Deadline()
	ctx = context.WithoutCancel(ctx)
	if limited {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end.Add(-writeReserve))
		defer cancel()
	}
	isMember, changedHands := false, false
	err = h.boards.Exclusive(ctx, boardID, func(ctx context.Context) (err error) {
		// Not Saving, which would go on after the time to answer.
		ctx, cancel := context.WithTimeout(ctx, savingLimit)
		defer cancel()
		isMember, err = access.IsMember(ctx, h.db, h.table, boardID, memberID)
		if err == nil && isMember {
			err = h.deleteMembership(ctx, boardID, owner.Value, memberID)
		}
		if changedHands = failedCondition(err); changedHands {
			return nil
		}
		return err
	})
	if changedHands {
		http.NotFound(w, req)
		return
	}
	if err != nil {
		requestlog.Error(ctx, "failed to remove member", err)
		http.Error(w, "failed to remove member", failureStatus(err))
		return
	}
	// Without a membership too, for what a failed attempt left connected.
	disconnectErr := h.disconnect(ctx, boardID, memberID, disconnectUntil)
	// Even if that failed: the next attempt finds no membership and tells nobody.
	if isMember {
		h.broadcaster.Broadcast(ctx, boardID, broadcast.Message{Type: broadcast.MemberRemoved, Member: memberID})
	}
	if disconnectErr != nil {
		requestlog.Error(ctx, "failed to disconnect removed member", disconnectErr)
		http.Error(w, "failed to disconnect the removed member, try again", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// disconnectLimit bounds how long closing the WebSockets of someone removed is
// tried. On a Lambda, which is stopped at its deadline, that ends answerReserve
// before it, to still tell the board, and writeReserve before it all else ends.
const (
	disconnectLimit = 5 * time.Second
	answerReserve   = 500 * time.Millisecond
	writeReserve    = 100 * time.Millisecond
)

// disconnect closes someone's WebSockets on the board, and tries again until the
// given time if that fails: they are no longer a member by then, so only a share
// dialog that was open meanwhile still offers to repeat the removal.
func (h *Handler) disconnect(ctx context.Context, boardID, userID string, until time.Time) error {
	if !time.Now().Before(until) {
		return h.broadcaster.Disconnect(ctx, boardID, userID)
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	for pause := 100 * time.Millisecond; ; pause *= 2 {
		err := h.broadcaster.Disconnect(ctx, boardID, userID)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// deleteMembership deletes a membership that isn't the owner's, provided the
// board still has that owner. One that doesn't exist counts as deleted.
func (h *Handler) deleteMembership(ctx context.Context, boardID, ownerID, memberID string) error {
	return h.writeMembership(ctx,
		types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
			TableName:                 aws.String(h.table),
			Key:                       access.Key(boardID, "META"),
			ConditionExpression:       aws.String("#owner = :owner"),
			ExpressionAttributeNames:  map[string]string{"#owner": "Owner"},
			ExpressionAttributeValues: map[string]types.AttributeValue{":owner": &types.AttributeValueMemberS{Value: ownerID}},
		}},
		types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(h.table), Key: access.Key(boardID, "MEMBER#"+memberID)}},
	)
}

// maxMembershipAttempts bounds how often a membership write that meets another
// write of the same items, such as the same removal, is tried.
const maxMembershipAttempts = 5

func (h *Handler) writeMembership(ctx context.Context, items ...types.TransactWriteItem) error {
	for attempt := 1; ; attempt++ {
		_, err := h.db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
		if attempt == maxMembershipAttempts || !canceledFor(err, "TransactionConflict") {
			return err
		}
		time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
	}
}

func failedCondition(err error) bool { return canceledFor(err, "ConditionalCheckFailed") }

// canceledFor says whether a transaction was canceled for the reason.
func canceledFor(err error, reason string) bool {
	var canceled *types.TransactionCanceledException
	return errors.As(err, &canceled) && slices.ContainsFunc(canceled.CancellationReasons,
		func(r types.CancellationReason) bool { return aws.ToString(r.Code) == reason })
}
