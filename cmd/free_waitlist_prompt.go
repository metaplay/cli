/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/muesli/cancelreader"
	"github.com/spf13/cobra"

	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

func reportFreeClaimFailure(cmd *cobra.Command, format string, client *portalapi.Client, failure environmentFailure) error {
	if environmentInteractive(format) {
		failure = offerFreeWaitlist(cmd.Context(), client, failure, os.Stdin, cmd.ErrOrStderr())
	}
	return writeEnvironmentFailure(cmd, format, failure, false)
}

// Membership is independent of creation. Preserve the original failure code
// and exit status, even after an explicitly confirmed signup.
func offerFreeWaitlist(ctx context.Context, client *portalapi.Client, failure environmentFailure, in io.Reader, out io.Writer) environmentFailure {
	if ctx.Err() != nil || failure.Code != "FREE_SHARED_CAPACITY" || failure.Details == nil || !failure.Details.WaitlistEligible || !portalapi.IsValidUUID(failure.Details.ProjectUUID) {
		return failure
	}
	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	membership, err := client.GetFreeEnvironmentWaitlist(checkCtx)
	cancel()
	if err != nil {
		lookup := waitlistFailure(err, "status")
		failure.NextStep = lookup.Message + " " + lookup.NextStep
		if lookup.SupportURL != "" {
			failure.SupportURL = lookup.SupportURL
		}
		return failure
	}
	leave := " To leave it, run '" + waitlistCommand + " --leave'."
	if membership.SignedUpAt != nil {
		failure.NextStep = "You are already on the free environment waitlist." + leave
		return failure
	}
	// The answer follows the question on the same line, as in the other prompts.
	if _, err := fmt.Fprint(out, "\n"+styles.RenderPrompt("All shared free capacity is in use. Join the waitlist for a free environment? [y/N]")+" "); err != nil {
		return failure
	}
	if !confirmFreeWaitlist(ctx, in) {
		return failure
	}
	joinCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := client.JoinFreeEnvironmentWaitlist(joinCtx, failure.Details.ProjectUUID); err != nil {
		signup := waitlistFailure(err, "join")
		failure.NextStep = signup.Message + " " + signup.NextStep
		if signup.SupportURL != "" {
			failure.SupportURL = signup.SupportURL
		}
		return failure
	}
	// Say so right away. The error that follows is about the environment, which was not created.
	_, _ = fmt.Fprintln(out, "\n"+styles.RenderSuccess("You joined the free environment waitlist."))
	failure.NextStep = "You joined the free environment waitlist. No environment was created." + leave
	return failure
}

// Cancel a pending terminal read when the CLI receives an interrupt.
func confirmFreeWaitlist(ctx context.Context, in io.Reader) bool {
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		return false
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { reader.Cancel(); close(done) })
	defer func() {
		if !stop() {
			<-done
		}
		_ = reader.Close()
	}()
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() || ctx.Err() != nil {
		return false
	}
	answer := strings.TrimSpace(scanner.Text())
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
}
