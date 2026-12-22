package messagix

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/messagix/table"
)

func (c *Client) ExecuteTasks(ctx context.Context, tasks ...socket.Task) (*table.LSTable, error) {
	if c == nil {
		return nil, ErrClientIsNil
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	tskm := c.newTaskManager()
	var hasSendTask bool
	for _, task := range tasks {
		if _, ok := task.(*socket.SendMessageTask); ok {
			hasSendTask = true
		}
		tskm.AddNewTask(task)
	}
	//tskm.setTraceId(methods.GenerateTraceID())

	payload, err := tskm.FinalizePayload()
	if err != nil {
		return nil, fmt.Errorf("failed to finalize payload: %w", err)
	}

	var sendStarted time.Time
	if hasSendTask {
		sendStarted = time.Now()
		c.mailboxResnapshot.beginSend()
		defer c.mailboxResnapshot.endSend()
	}
	resp, err := c.makeLSRequest(ctx, payload, 3)
	if err != nil {
		return nil, err
	}

	tbl, err := resp.Parse(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	c.observeTaskTable(tbl, sendStarted)

	return tbl, nil
}

func (c *Client) ExecuteStatelessTask(ctx context.Context, task socket.Task) error {
	if c == nil {
		return ErrClientIsNil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	innerPayload, queueName := task.Create()
	label := task.GetLabel()
	if queueName != "" {
		return fmt.Errorf("tried to execute stateful task %s as stateless", label)
	}
	innerPayloadMarshalled, err := json.Marshal(innerPayload)
	if err != nil {
		return fmt.Errorf("failed to marshal inner task %s payload: %w", label, err)
	}
	outerPayload := socket.StatelessTaskData{
		Label:   label,
		Payload: string(innerPayloadMarshalled),
		Version: strconv.FormatInt(c.configs.VersionID, 10),
	}
	outerPayloadMarshalled, err := json.Marshal(outerPayload)
	if err != nil {
		return fmt.Errorf("failed to marshal outer task %s payload: %w", label, err)
	}
	_, err = c.makeLSRequest(ctx, outerPayloadMarshalled, 4)
	return err
}
