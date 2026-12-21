/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tui"
	"github.com/metaplay/cli/pkg/portalapi"
	"github.com/metaplay/cli/pkg/styles"
)

const autoAgreeHelp = "Automatically accept all outstanding personal agreements"

func ensureSdkDownloadContractsAccepted(ctx context.Context, portalClient *portalapi.Client, autoAgree bool) error {
	return acceptSdkAgreements(ctx, portalClient, autoAgree, tui.DoConfirmQuestion,
		"Use --auto-agree to accept all outstanding personal agreements in non-interactive mode")
}

// acceptSdkAgreements accepts the user's outstanding agreements, asking the user unless autoAgree is
// set. In non-interactive mode, an outstanding agreement is an error, with nonInteractiveSuggestion.
func acceptSdkAgreements(ctx context.Context, client *portalapi.Client, autoAgree bool, confirm func(context.Context, string) (bool, error), nonInteractiveSuggestion string) error {
	outstanding, err := client.ListAgreements(ctx)
	if err != nil {
		return err
	}
	for _, a := range outstanding.Agreements {
		label := fmt.Sprintf("%s (version %s)", a.Name, a.Version)
		if !autoAgree {
			if !tui.IsInteractiveMode() {
				return clierrors.Newf("Agreement to %s is required (%s)", label, a.Url).WithSuggestion(nonInteractiveSuggestion)
			}
			agreed, err := confirm(ctx, fmt.Sprintf("Do you agree to %s?\n%s", label, a.Url))
			if err != nil {
				return err
			}
			if !agreed {
				return fmt.Errorf("cannot continue without accepting %s", label)
			}
		}
		if _, err := client.AcceptAgreement(ctx, a.AgreementId); err != nil {
			return fmt.Errorf("accept %s: %w", label, err)
		}
		log.Info().Msgf(" %s Agreed to %s!", styles.RenderSuccess("✓"), label)
	}
	return nil
}
