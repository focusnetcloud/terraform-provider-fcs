package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
)

func waitForNATOperation(ctx context.Context, c *client.Client, gatewayID, opID string, interval, timeout time.Duration) (*client.NATOperation, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var last *client.NATOperation
	lastStatus := "unknown"
	for {
		op, err := c.GetNATOperation(ctx, gatewayID, opID)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			var apiErr *client.APIError
			_ = errors.As(err, &apiErr)
			correlation := ""
			if apiErr != nil {
				correlation = apiErr.CorrelationID
			}
			code := client.NATErrorCode(err, "nat_operation_read_failed")
			if !client.IsRetryableReadError(err) {
				client.LogNATEvent(ctx, "wait", "failed", code, correlation, "Could not read the NAT operation")
				return last, fmt.Errorf("could not read NAT operation %s (%s, correlation ID %q)", opID, code, correlation)
			}
			client.LogNATEvent(ctx, "wait", "retrying", code, correlation, "Could not read the NAT operation")
		} else {
			last, lastStatus = op, op.Status
			if op.Done {
				if op.ErrorCode == "" && (op.Status == "active" || op.Status == "completed") {
					return op, nil
				}
				code := client.NATErrorCode(&client.APIError{Code: op.ErrorCode}, "nat_operation_failed")
				client.LogNATEvent(ctx, "wait", "failed", code, op.CorrelationID, "NAT operation reached an unsuccessful final state")
				return op, fmt.Errorf("NAT operation %s ended with status %q (%s, correlation ID %q)", opID, op.Status, code, op.CorrelationID)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(jitter(interval)):
		}
		if ctx.Err() != nil {
			break
		}
	}
	client.LogNATEvent(ctx, "wait", "failed", "nat_operation_wait_ended", "", "Waiting for the NAT operation ended")
	return last, fmt.Errorf("waiting for NAT operation %s (last status %q): %w", opID, lastStatus, ctx.Err())
}
