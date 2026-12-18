/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tenantapi"
	"github.com/metaplay/cli/pkg/metahttp"
)

// useTenantV1 selects a route before dispatch. Older servers either lack discovery
// or advertise only the operations they knew when discovery was introduced.
// An explicit list containing only newer versions must not trigger a legacy call.
func (target *TargetEnvironment) useTenantV1(ctx context.Context, capability string) (bool, error) {
	req, err := tenantapi.NewGetTenantCapabilitiesRequest("/", target.HumanID)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := target.StackApiClient.Resty.R().SetContext(ctx).Execute(req.Method, req.URL.RequestURI())
	if err != nil {
		return false, clierrors.Wrap(err, "Failed to discover supported stack operations")
	}
	switch res.StatusCode() {
	case http.StatusNotFound:
		return false, nil
	case http.StatusOK:
	default:
		return false, &metahttp.HTTPError{StatusCode: res.StatusCode(), Method: req.Method, URL: res.Request.URL}
	}
	var doc tenantapi.TenantCapabilities
	if err := json.Unmarshal(res.Body(), &doc); err != nil || doc.Capabilities == nil {
		return false, clierrors.New("The stack returned invalid capability information")
	}
	versions, offered := doc.Capabilities[capability]
	if !offered {
		return false, nil
	}
	if slices.Contains(versions, "v1") {
		return true, nil
	}
	if slices.Contains(versions, "alpha") {
		return false, nil
	}
	return false, clierrors.Newf("This CLI does not support the versions of %s offered by the stack", capability).WithSuggestion("Update the Metaplay CLI and try again")
}
