/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/golang-jwt/jwt/v5"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/pkg/httputil"
	"github.com/rs/zerolog/log"
)

// AccessTokenExpiresAt returns when the access token of the tokenSet expires.
func AccessTokenExpiresAt(tokenSet *TokenSet) (time.Time, error) {
	// Parse the token without validation
	token, _, err := jwt.NewParser().ParseUnverified(tokenSet.AccessToken, jwt.MapClaims{})
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to parse token: %w", err)
	}

	// Extract claims
	if claims, ok := token.Claims.(jwt.MapClaims); ok {
		// Check for the "exp" claim
		if exp, ok := claims["exp"].(float64); ok {
			// Convert Unix timestamp to time.Time
			return time.Unix(int64(exp), 0), nil
		}
		return time.Time{}, fmt.Errorf("token does not contain an 'exp' claim")
	}

	return time.Time{}, fmt.Errorf("failed to parse claims")
}

// refreshTimeout bounds a token refresh, retries included. It is held under the
// session lock, so it must end well within sessionLockTimeout.
var refreshTimeout = 20 * time.Second

// earlyRefreshTimeout bounds the refresh of a token that still works, which a
// caller asking for it to stay valid a while triggers early. Giving up on it
// costs nothing, since the current token is handed on instead, and processes
// waiting for the session lock meanwhile get theirs sooner.
var earlyRefreshTimeout = 5 * time.Second

// errGrantRefused is the cause of a refresh the token endpoint refused, after
// which the session is gone. Other failures to refresh leave it in place.
var errGrantRefused = errors.New("token endpoint refused the refresh grant")

// Load the current token set. If not logged in, just return empty tokens.
// If logged in and tokens have expired, refresh the tokens. If the refresh
// fails, return an error. refreshTokenSet decides whether the session is kept.
func LoadAndRefreshTokenSet(authProvider *AuthProviderConfig) (*TokenSet, error) {
	return LoadAndRefreshTokenSetValidFor(authProvider, 0)
}

// LoadAndRefreshTokenSetValidFor is LoadAndRefreshTokenSet, but also refreshes
// tokens that expire within validFor, for a caller handing the token on to
// something that will hold it that long. If that early refresh fails, other
// than by the grant being refused, the current token is handed on instead,
// since it still works until it expires; the next call tries the refresh again.
// A machine user's token, which cannot be refreshed, is likewise handed on until
// it expires.
func LoadAndRefreshTokenSetValidFor(authProvider *AuthProviderConfig, validFor time.Duration) (*TokenSet, error) {
	// Hold the session lock from loading the session to saving its refresh. A
	// process that waited for it then loads the refreshed tokens, rather than
	// presenting the refresh token again, which revokes the session.
	unlock, err := lockSessionStore()
	if err != nil {
		return nil, err
	}
	defer unlock()

	// Get current session (including credentials).
	sessionState, err := loadSessionState(authProvider)
	if err != nil {
		// A provider mismatch already names the command that resolves it. Wrapping
		// buries that: displayError prints only the outermost suggestion, and a bare
		// 'metaplay auth login' signs in to the default provider rather than the one
		// asked for, so following the hint changes nothing.
		if errors.Is(err, ErrSessionProviderMismatch) {
			return nil, err
		}
		return nil, clierrors.Wrap(err, "Failed to load stored credentials").
			WithSuggestion("Run 'metaplay auth login' to re-authenticate")
	}

	// If no tokens, user is not logged in; return empty token set.
	if sessionState == nil {
		return nil, nil
	}

	// Resolve when access token expires.
	tokenSet := sessionState.TokenSet
	expiresAt, err := AccessTokenExpiresAt(tokenSet)
	if err != nil {
		return nil, clierrors.Wrap(err, "Failed to parse access token expiration").
			WithSuggestion("Run 'metaplay auth login' to re-authenticate")
	}

	// Compare expiration time with the current time, plus the validity needed.
	now := time.Now()
	stillValid := now.Before(expiresAt)
	needsRefresh := now.Add(validFor).After(expiresAt)

	// Refresh the tokenSet (if we have a refresh token -- machine users do not).
	if needsRefresh {
		if tokenSet.RefreshToken != "" {
			// Refresh the tokenSet, only briefly if the current one still works.
			timeout := refreshTimeout
			if stillValid {
				timeout = earlyRefreshTimeout
			}
			refreshed, err := refreshTokenSet(tokenSet, authProvider, timeout)
			if err != nil {
				if stillValid && !errors.Is(err, errGrantRefused) {
					log.Warn().Msgf("Could not refresh the session, so using the current access token until it expires at %s", expiresAt.Format(time.TimeOnly))
					return tokenSet, nil
				}
				// displayError prints only the outermost suggestion, so carry up the
				// one saying what to do about this failure, where there is one.
				suggestion := "Your session may have expired. Run 'metaplay auth login' to re-authenticate"
				if cause, ok := clierrors.AsCLIError(err); ok && cause.Suggestion != "" {
					suggestion = cause.Suggestion
				}
				return nil, clierrors.Wrap(err, "Failed to refresh authentication tokens").
					WithSuggestion(suggestion)
			}
			tokenSet = refreshed

			// Persist the refreshed tokens. The refresh has spent the stored refresh
			// token, so if they cannot be saved, this process holds the only good
			// ones: use them rather than fail as well.
			err = saveSessionState(authProvider, sessionState.UserType, tokenSet)
			if err != nil {
				log.Warn().Msgf("Failed to save the refreshed session, so the next command will ask you to log in again: %v", err)
			}
		} else if !stillValid {
			return nil, clierrors.New("Access token has expired and cannot be refreshed").
				WithSuggestion("Run 'metaplay auth machine-login' to obtain new credentials")
		}
	}

	return tokenSet, nil
}

// Refresh the tokenSet. Return a new tokenSet that was returned by the token endpoint.
// The caller holds the session lock. The refresh gives up after timeout, retries
// included.
func refreshTokenSet(tokenSet *TokenSet, authProvider *AuthProviderConfig, timeout time.Duration) (*TokenSet, error) {
	// Create URL-encoded form data
	data := url.Values{}
	data.Set("grant_type", "refresh_token")
	data.Set("refresh_token", tokenSet.RefreshToken)
	data.Set("scope", authProvider.Scopes) //"openid offline_access")
	data.Set("client_id", authProvider.ClientID)

	// Make the HTTP request with retry logic, within a deadline: the session lock
	// is held throughout. The request is retried only when it cannot have reached
	// the token endpoint, since presenting a refresh token twice can revoke the
	// session.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	body, statusCode, err := httputil.PostForm(ctx, httputil.NewRetryClient(), authProvider.TokenEndpoint, data)
	if err != nil {
		log.Error().Msgf("Failed to refresh tokens via endpoint %s: %v", authProvider.TokenEndpoint, err)
		if err.Error() == "x509: certificate signed by unknown authority" {
			return nil, clierrors.Wrap(err, "SSL certificate validation failed during token refresh").
				WithSuggestion("Check your network connection — someone may be intercepting your traffic")
		}
		return nil, clierrors.Wrapf(err, "Failed to refresh tokens via %s", authProvider.TokenEndpoint).
			WithSuggestion("Check your network connection and try again")
	}

	// Check for a non-OK response (after retries exhausted for transient errors)
	if statusCode != http.StatusOK {
		log.Error().Msgf("Failed to refresh tokens. Response: %s", body)

		// Only a refused grant ends the session. Anything else, such as a server
		// error outlasting the retries, says nothing about the session, so keep it
		// for the next attempt.
		if !isGrantRefused(statusCode, body) {
			return nil, clierrors.Newf("Token endpoint %s answered the refresh with status %d", authProvider.TokenEndpoint, statusCode).
				WithSuggestion("Try again in a moment")
		}

		// Remove the session state (something has gone badly wrong).
		log.Debug().Msg("Clearing local credentials...")
		err = deleteSessionState(authProvider)
		if err != nil {
			// Still a refused grant, though the session outlived it: an early
			// refresh must not hand on its token and retry the dead grant.
			return nil, clierrors.Wrap(fmt.Errorf("%w (status %d), and removing the session failed: %w", errGrantRefused, statusCode, err), "Failed to clean up expired credentials")
		}

		log.Debug().Msg("Local credentials removed.")
		return nil, clierrors.New("Session expired and could not be refreshed").
			WithCause(fmt.Errorf("%w: status %d", errGrantRefused, statusCode)).
			WithSuggestion("Run 'metaplay auth login' to re-authenticate")
	}

	var tokens TokenSet
	err = json.Unmarshal(body, &tokens)
	if err != nil {
		log.Error().Msgf("Failed to parse tokens from response: %v", err)
		return nil, clierrors.Wrap(err, "Failed to parse authentication tokens")
	}

	return mergeRefreshedTokenSet(tokenSet, &tokens), nil
}

// isGrantRefused reports whether a failed refresh means the refresh token is no
// good: RFC 6749 names that invalid_grant, which some servers send with a
// status other than 400 (Auth0 uses 403). A response naming no error at all is
// taken as refused if it has the status the RFC gives errors, 400, or 401 for
// the client.
func isGrantRefused(statusCode int, body []byte) bool {
	var response struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &response) == nil && response.Error != "" {
		return response.Error == "invalid_grant"
	}
	return statusCode == http.StatusBadRequest || statusCode == http.StatusUnauthorized
}

// mergeRefreshedTokenSet treats the refresh response as a delta: access_token comes from it,
// while id_token and refresh_token are carried forward when omitted (Ory drops id_token on
// refresh; refresh_token may be absent when rotation is disabled).
func mergeRefreshedTokenSet(previous, refreshed *TokenSet) *TokenSet {
	merged := *refreshed
	if merged.IDToken == "" {
		merged.IDToken = previous.IDToken
	}
	if merged.RefreshToken == "" {
		merged.RefreshToken = previous.RefreshToken
	}
	return &merged
}
