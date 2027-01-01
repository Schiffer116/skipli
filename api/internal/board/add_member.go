package board

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/Schiffer116/skipli/api/internal/access"
	"github.com/Schiffer116/skipli/api/internal/auth"
)

// addMember makes the invitee a member, or leaves the membership they have as it
// is, and answers 200 and whether it added them. The write itself checks that the
// board exists (else 404) and that the inviter is still a member (else 403):
// someone removed while their invitation is under way could otherwise let
// themselves back in.
func (h *Handler) addMember(ctx context.Context, boardID, inviterID string, invitee auth.User) (added bool, status int, err error) {
	// Nobody can give themselves a membership: they have one, or just lost it.
	if invitee.ID == inviterID {
		return false, http.StatusOK, nil
	}
	exists := func(sk string) types.TransactWriteItem {
		return types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
			TableName:           aws.String(h.table),
			Key:                 access.Key(boardID, sk),
			ConditionExpression: aws.String("attribute_exists(PK)"),
		}}
	}
	membership := access.Key(boardID, "MEMBER#"+invitee.ID)
	membership["Member"] = &types.AttributeValueMemberS{Value: invitee.ID}
	membership["Email"] = &types.AttributeValueMemberS{Value: invitee.Email}
	membership["Order"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(time.Now().UnixMilli(), 10)}

	err = h.writeMembership(ctx,
		exists("META"),
		exists("MEMBER#"+inviterID),
		types.TransactWriteItem{Put: &types.Put{
			TableName:           aws.String(h.table),
			Item:                membership,
			ConditionExpression: aws.String("attribute_not_exists(PK)"),
		}},
	)
	if !failedCondition(err) {
		return err == nil, http.StatusOK, err
	}
	// The reasons are in the order of the items. The last is that the invitee is
	// a member already.
	var canceled *types.TransactionCanceledException
	errors.As(err, &canceled)
	for i, status := range []int{http.StatusNotFound, http.StatusForbidden} {
		if aws.ToString(canceled.CancellationReasons[i].Code) == "ConditionalCheckFailed" {
			return false, status, nil
		}
	}
	return false, http.StatusOK, nil
}
