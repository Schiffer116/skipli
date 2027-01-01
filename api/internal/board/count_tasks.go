package board

import (
	"context"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// maxCountsAtOnce bounds how many boards' tasks one request counts at the same
// time, so that someone with many boards doesn't crowd out everyone else.
const maxCountsAtOnce = 10

// countTasks fills in the task counts of the boards. The first failure stops
// the rest.
func (h *Handler) countTasks(ctx context.Context, boards []Board) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var wg sync.WaitGroup
	slots := make(chan struct{}, maxCountsAtOnce)
	for i := range boards {
		slots <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := h.countBoardTasks(ctx, &boards[i]); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (h *Handler) countBoardTasks(ctx context.Context, board *Board) error {
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("PK").Equal(expression.Value(board.ID)).
			And(expression.Key("SK").BeginsWith("TASK#"))).
		WithProjection(expression.NamesList(expression.Name("Status"))).
		Build()
	if err != nil {
		return err
	}

	pages := dynamodb.NewQueryPaginator(h.db, &dynamodb.QueryInput{
		TableName:                 aws.String(h.table),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		KeyConditionExpression:    expr.KeyCondition(),
		ProjectionExpression:      expr.Projection(),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		var tasks []struct{ Status string }
		if err := attributevalue.UnmarshalListOfMaps(page.Items, &tasks); err != nil {
			return err
		}
		for _, t := range tasks {
			board.TaskCount++
			if t.Status == "done" {
				board.DoneCount++
			}
		}
	}
	return nil
}
