/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package cmd

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/version"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/llmdocsclient"
	"github.com/metaplay/cli/pkg/styles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const defaultLLMDocsTarget = "llm-docs-grpc.platform.metaplay.dev:443"

// Per-RPC deadlines. These bound the total time spent on a single call
// (including TLS handshake) so a hung server cannot wedge the CLI. Search
// gets a longer budget because hybrid BM25 + embedding retrieval is the
// slowest endpoint on the server.
const (
	llmDocsDefaultTimeout = 30 * time.Second
	llmDocsSearchTimeout  = 60 * time.Second
)

var llmDocsCmd = &cobra.Command{
	Use:   "llm-docs",
	Short: "Query the Metaplay LLM-friendly documentation service (machine use only)",
}

func init() {
	llmDocsCmd.GroupID = "other"
	rootCmd.AddCommand(llmDocsCmd)
}

// newLLMDocsClient resolves the caller's session and project once, dials the
// llm-docs gRPC service with the bearer token attached to the transport, and
// returns the RequestMetadata to include in every RPC body. All metadata is
// best-effort; missing values are simply omitted. Caller must Close the client.
func newLLMDocsClient() (*llmDocsClient, *llmdocsclient.RequestMetadata, error) {
	reqMeta := &llmdocsclient.RequestMetadata{}

	// Project metadata from metaplay-project.yaml (if any).
	project, err := tryResolveProject()
	if err != nil {
		log.Debug().Msgf("llm-docs: skipping project metadata, project failed to load: %v", err)
	} else if project != nil {
		if id := project.Config.ProjectHumanID; id != "" {
			reqMeta.ProjectId = &id
		}
		if sdkVersion, err := project.SdkVersion(); err != nil {
			log.Debug().Msgf("llm-docs: skipping SDK version, SDK metadata failed to load: %v", err)
		} else {
			v := sdkVersion.String()
			reqMeta.SdkVersion = &v
		}
	}

	target := strings.TrimSpace(os.Getenv("METAPLAYCLI_LLM_DOCS_ADDR"))
	isOverrideTarget := target != ""
	if target == "" {
		target = defaultLLMDocsTarget
	}

	// Auth + user identity from the persisted session (if any).
	// We deliberately use LoadSessionState (not LoadAndRefreshTokenSet) here:
	// a failed refresh would delete the session, and a best-effort metadata
	// read must never have that side effect.
	//
	// A session from a provider other than the built-in one belongs to a different
	// platform, and the default target is operated by Metaplay: presenting that
	// session there would hand a foreign platform's credential (and the identity
	// derived from it) to a service that is not its audience. Such a session is
	// used only when the caller has pointed at a different llm-docs service of
	// their own with METAPLAYCLI_LLM_DOCS_ADDR.
	var accessToken string
	authProvider, err := auth.NewDefaultAuthProvider()
	if err != nil {
		log.Debug().Msgf("llm-docs: skipping auth metadata, failed to resolve auth provider: %v", err)
	} else if !authProvider.IsBuiltinMetaplayAuth() && !isOverrideTarget {
		stderrLogger.Info().Msgf(styles.RenderMuted("llm-docs: auth token withheld (session belongs to auth provider '%s', and %s is a Metaplay service)"), authProvider.Name, target)
	} else if sessionState, err := auth.LoadSessionState(authProvider); err != nil {
		log.Debug().Msgf("llm-docs: skipping auth metadata, failed to load session: %v", err)
	} else if sessionState != nil {
		accessToken = sessionState.TokenSet.AccessToken
		sub, email := userIdentityFromTokens(sessionState.TokenSet)
		if sub != "" {
			reqMeta.UserId = &sub
		}
		if email != "" {
			reqMeta.UserEmail = &email
		}
	}

	insecureForced := isTruthy(os.Getenv("METAPLAYCLI_LLM_DOCS_INSECURE"))
	useInsecure := insecureForced || isLoopbackTarget(target)

	// Never send the bearer token when the user has explicitly forced
	// insecure transport: the target may be non-loopback, which would leak
	// the token in cleartext. Loopback auto-insecure keeps the token so
	// local dev workflows can still exercise authenticated paths.
	if insecureForced {
		if accessToken != "" {
			stderrLogger.Info().Msg(styles.RenderMuted("llm-docs: auth token withheld (METAPLAYCLI_LLM_DOCS_INSECURE is set)"))
		}
		accessToken = ""
	}

	dialOpts := []grpc.DialOption{
		grpc.WithUserAgent(fmt.Sprintf("MetaplayCLI/%s", version.AppVersion)),
		grpc.WithPerRPCCredentials(bearerCredentials{token: accessToken, requireTLS: !useInsecure}),
		grpc.WithUnaryInterceptor(printLLMDocsVersionNotice),
	}
	if useInsecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
		})))
	}

	if isOverrideTarget {
		transportMode := "tls"
		if useInsecure {
			transportMode = "insecure"
		}
		stderrLogger.Info().Msgf(styles.RenderMuted("llm-docs target: %s (%s)"), target, transportMode)
	}

	client, err := llmdocsclient.NewClient(target, dialOpts...)
	if err != nil {
		return nil, nil, clierrors.Wrapf(err, "Failed to prepare llm-docs client for %s", target).
			WithSuggestion("Set METAPLAYCLI_LLM_DOCS_ADDR to override the gRPC target; loopback targets use plaintext automatically")
	}
	return &llmDocsClient{Client: client, target: target}, reqMeta, nil
}

// llmDocsVersionNoticeHeader is a response header with a notice from the service.
const llmDocsVersionNoticeHeader = "x-sdk-version-notice"

// printLLMDocsVersionNotice is a client interceptor that prints the service's
// notice, if any, to stderr. For internal development use.
func printLLMDocsVersionNotice(ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	var header metadata.MD
	err := invoker(ctx, method, req, reply, conn, append(opts, grpc.Header(&header))...)
	for _, notice := range header.Get(llmDocsVersionNoticeHeader) {
		stderrLogger.Warn().Msgf("%s", styles.RenderWarning("llm-docs: "+notice))
	}
	return err
}

type llmDocsClient struct {
	*llmdocsclient.Client
	target string
}

func isLoopbackTarget(target string) bool {
	host := target
	if parsedHost, _, err := net.SplitHostPort(target); err == nil {
		host = parsedHost
	}

	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// bearerCredentials attaches a captured bearer token to every outgoing RPC.
// The token is resolved once per command and captured at dial time.
type bearerCredentials struct {
	token      string
	requireTLS bool
}

func (c bearerCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	if c.token == "" {
		return nil, nil
	}
	return map[string]string{"authorization": "Bearer " + c.token}, nil
}

func (c bearerCredentials) RequireTransportSecurity() bool {
	return c.requireTLS
}

func (c *llmDocsClient) wrapError(err error, action string) error {
	if err == nil {
		return nil
	}

	st, ok := status.FromError(err)
	if !ok {
		return clierrors.Wrapf(err, "Failed to %s via llm-docs", action)
	}

	switch st.Code() {
	case codes.InvalidArgument:
		return clierrors.Newf("Invalid llm-docs request while trying to %s", action).
			WithDetails(st.Message())
	case codes.Unauthenticated:
		return clierrors.Newf("llm-docs authentication failed while trying to %s", action).
			WithDetails(st.Message()).
			WithSuggestion("Run 'metaplay auth login' to sign in")
	case codes.PermissionDenied:
		return clierrors.Newf("Your account is not permitted to %s via llm-docs", action).
			WithDetails(st.Message()).
			WithSuggestion("Contact your Metaplay project administrator to request access")
	case codes.NotFound:
		return clierrors.Newf("llm-docs returned not found while trying to %s", action).
			WithDetails(st.Message()).
			WithSuggestion("Check the path; use 'metaplay llm-docs read index.md' to see the catalog")
	case codes.FailedPrecondition:
		cliErr := clierrors.Newf("llm-docs could not %s", action).
			WithDetails(st.Message())
		// The server reports "path is a directory: <path>" when 'read' is
		// given a directory.
		if dir, isDir := strings.CutPrefix(st.Message(), "path is a directory"); isDir {
			dir = strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(dir, ":")), "/")
			if dir == "" {
				dir = "<path>"
			}
			// Only a few directories have an index.md, so listing comes first.
			cliErr = cliErr.WithSuggestion(fmt.Sprintf("This path is a directory; list it with 'metaplay llm-docs glob \"*\" --path \"%s\"' (some directories also have an index.md)", dir))
		}
		return cliErr
	case codes.OutOfRange:
		return clierrors.Newf("Requested range is out of bounds while trying to %s", action).
			WithDetails(st.Message()).
			WithSuggestion("Use a smaller --offset; the details above give the file's line count")
	case codes.Canceled:
		return clierrors.Wrapf(err, "llm-docs request was cancelled while trying to %s", action)
	case codes.DeadlineExceeded:
		return clierrors.Wrapf(err, "llm-docs request timed out while trying to %s", action).
			WithSuggestion("Retry the command; if this persists, the service may be overloaded")
	case codes.Unavailable:
		if isNetworkAccessDenied(c.target) {
			return clierrors.Wrapf(err, "Cannot connect to %s", c.target).
				WithSuggestion("A restricted sandbox may be blocking network access")
		}
		return clierrors.Wrapf(err, "llm-docs service is unavailable while trying to %s", action).
			WithSuggestion("Check your network connection, or set METAPLAYCLI_LLM_DOCS_ADDR to override the gRPC target")
	default:
		return clierrors.Wrapf(err, "Failed to %s via llm-docs", action)
	}
}

// printLLMDocsContent writes server-provided content directly to stdout,
// bypassing the logger so --verbose does not prefix it with timestamps or
// log levels. Ensures a single trailing newline for consistency.
func printLLMDocsContent(content string) {
	fmt.Print(content)
	if !strings.HasSuffix(content, "\n") {
		fmt.Println()
	}
}

// userIdentityFromTokens returns the user's subject and email, decoded
// locally from the JWTs in the token set. Prefers the ID token (which has
// richer profile claims) and falls back to the access token for `sub`.
// Returns empty strings on any decode failure.
func userIdentityFromTokens(tokenSet *auth.TokenSet) (sub, email string) {
	for _, raw := range []string{tokenSet.IDToken, tokenSet.AccessToken} {
		if raw == "" {
			continue
		}
		parsed, _, err := jwt.NewParser().ParseUnverified(raw, jwt.MapClaims{})
		if err != nil {
			continue
		}
		claims, ok := parsed.Claims.(jwt.MapClaims)
		if !ok {
			continue
		}
		if sub == "" {
			if v, _ := claims["sub"].(string); v != "" {
				sub = v
			}
		}
		if email == "" {
			if v, _ := claims["email"].(string); v != "" {
				email = v
			}
		}
		if sub != "" && email != "" {
			break
		}
	}
	return sub, email
}
