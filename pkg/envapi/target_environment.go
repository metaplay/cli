/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package envapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	clierrors "github.com/metaplay/cli/internal/errors"
	"github.com/metaplay/cli/internal/tenantapi"
	"github.com/metaplay/cli/pkg/auth"
	"github.com/metaplay/cli/pkg/common"
	"github.com/metaplay/cli/pkg/metahttp"
	"github.com/rs/zerolog/log"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	clientauthenticationv1beta1 "k8s.io/client-go/pkg/apis/clientauthentication/v1beta1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Wrapper object for accessing an environment within a target stack.
type TargetEnvironment struct {
	TokenSet        *auth.TokenSet   // Tokens to use to access the environment.
	StackApiBaseURL string           // Base URL of the StackAPI, eg, 'https://infra.<stack>/stackapi'
	HumanID         string           // Environment human ID, eg, 'lovely-wombats-build-nimbly'. Same as Kubernetes namespace.
	StackApiClient  *metahttp.Client // HTTP client to access environment StackAPI.

	primaryKubeClient *KubeClient       // Lazily initialized KubeClient.
	targetGameServer  *TargetGameServer // Lazily initialized TargetGameServer.
}

// Container for AWS access credentials into the target environment.
// The JSON names match those used by AWS.
type AWSCredentials struct {
	Version         int    `json:"Version"`
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string `json:"SecretAccessKey"`
	SessionToken    string `json:"SessionToken"`
	Expiration      string `json:"Expiration"`
}

// Container for access information to an environment's docker registry.
type DockerCredentials struct {
	Username string
	Password string
	// The registry, in one of two shapes: ECR's proxy endpoint, scheme and all
	// ('https://<id>.dkr.ecr...'), or the bare host a stack that issues its own
	// credentials reports. Not a name a registry client will parse.
	RegistryURL string
}

func NewTargetEnvironment(tokenSet *auth.TokenSet, stackDomain, humanID string) *TargetEnvironment {
	var stackApiBaseURL string
	if common.StackApiBaseURLOverride != "" {
		stackApiBaseURL = common.StackApiBaseURLOverride
		log.Debug().Msgf("Using StackAPI base URL override %s (set via METAPLAYCLI_STACKAPI_BASEURL)", stackApiBaseURL)
	} else {
		stackApiBaseURL = fmt.Sprintf("https://infra.%s/stackapi", stackDomain)
	}
	return NewTargetEnvironmentAtStackAPI(tokenSet, stackApiBaseURL, humanID)
}

// NewTargetEnvironmentAtStackAPI is NewTargetEnvironment for a caller that
// already holds the StackAPI base URL and would otherwise have to take it apart
// to recover a stack domain this type never stores.
func NewTargetEnvironmentAtStackAPI(tokenSet *auth.TokenSet, stackApiBaseURL, humanID string) *TargetEnvironment {
	log.Debug().Msgf("Create TargetEnvironment with stackApiBaseURL=%s", stackApiBaseURL)
	return &TargetEnvironment{
		TokenSet:        tokenSet,
		StackApiBaseURL: stackApiBaseURL,
		HumanID:         humanID,
		StackApiClient:  metahttp.NewJSONClient(tokenSet, stackApiBaseURL),
	}
}

func (target *TargetEnvironment) GetKubernetesNamespace() string {
	return target.HumanID
}

// Get a Kubernetes client for the primary cluster.
func (target *TargetEnvironment) GetPrimaryKubeClient() (*KubeClient, error) {
	// If already created, just return the earlier instance.
	if target.primaryKubeClient != nil {
		return target.primaryKubeClient, nil
	}

	// Initialize RestConfig when creating a new target environment
	kubeconfig, err := target.GetKubeConfigWithEmbeddedCredentials()
	if err != nil {
		return nil, err
	}

	restConfig, err := clientcmd.RESTConfigFromKubeConfig([]byte(kubeconfig))
	if err != nil {
		return nil, fmt.Errorf("failed to create Kubernetes REST config from kubeconfig")
	}

	// Create a new scheme and codec factory
	scheme := runtime.NewScheme()
	codecs := serializer.NewCodecFactory(scheme)

	// Create REST client config
	config := rest.CopyConfig(restConfig)
	config.APIPath = "/api"
	config.GroupVersion = &schema.GroupVersion{Group: "", Version: "v1"}
	config.NegotiatedSerializer = codecs.WithoutConversion()

	// Create REST client.
	restClient, err := rest.RESTClientFor(config)
	if err != nil {
		return nil, err
	}

	// Create the Kubernetes static clientset.
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create Kubernetes clientset: %w", err)
	}

	// Create a Kubernetes DynamicClient.
	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic Kubernetes client: %w", err)
	}

	// Create and store the KubeClient for primary cluster.
	target.primaryKubeClient = &KubeClient{
		Namespace:     target.GetKubernetesNamespace(),
		KubeConfig:    kubeconfig,
		RestConfig:    restConfig,
		RestClient:    restClient,
		Clientset:     clientset,
		DynamicClient: dynamicClient,
	}

	return target.primaryKubeClient, nil
}

func (target *TargetEnvironment) tryGetGameServerNewCR(ctx context.Context, kubeCli *KubeClient) (*TargetGameServer, error) {
	// Try to get the gameserver CR used by the new operator.
	newGameServerCR, err := getGameServerNewCR(ctx, kubeCli)
	if err != nil {
		return nil, err
	}
	if newGameServerCR == nil {
		return nil, nil
	}

	// Resolve all clusters.
	primaryCluster := &TargetCluster{
		KubeClient: kubeCli,
	}

	// Resolve all clusters.
	clusters := []TargetCluster{
		*primaryCluster,
		// \todo properly resolve edge clusters
	}

	// Find all shard sets belonging to this gameserver.
	// \todo check that this is correct
	shardSets := []TargetShardSet{}
	for _, spec := range newGameServerCR.Spec.Shards {
		shardSets = append(shardSets, TargetShardSet{
			Name:    spec.Name,
			Cluster: primaryCluster, // \todo handle other clusters
		})
	}

	// Create and store gameserver CR wrapper instance.
	log.Debug().Msgf("Found new gameserver CR: name=%s, resourceVersion=%s, UID=%s", newGameServerCR.GetName(), newGameServerCR.GetResourceVersion(), newGameServerCR.GetUID())
	return &TargetGameServer{
		Namespace:       target.HumanID,
		GameServerNewCR: newGameServerCR,
		Clusters:        clusters,
		ShardSets:       shardSets,
	}, nil
}

func (target *TargetEnvironment) tryGetGameServerOldCR(ctx context.Context, kubeCli *KubeClient) (*TargetGameServer, error) {
	// If new operator CR not found, assume we have a old CR.
	log.Debug().Msgf("... new gameserver CR not found; assume old operator")
	gameserverCR, err := getGameServerOldCR(ctx, kubeCli)
	if err != nil {
		return nil, err
	}
	if gameserverCR == nil {
		return nil, nil
	}

	// Only primary cluster supported with old operator.
	clusters := []TargetCluster{
		{
			KubeClient: kubeCli,
		},
	}

	// Find all shard sets belonging to this gameserver.
	// With old operator, all shard sets are on the primary cluster.
	// \todo check that this is correct
	shardSets := []TargetShardSet{}
	for _, spec := range gameserverCR.Spec.ShardSpec {
		shardSets = append(shardSets, TargetShardSet{
			Name:    spec.Name,
			Cluster: &clusters[0], // only primary cluster is supported
		})
	}

	// Create and store gameserver CR wrapper instance.
	return &TargetGameServer{
		Namespace:       target.HumanID,
		GameServerOldCR: gameserverCR,
		Clusters:        clusters,
		ShardSets:       shardSets,
	}, nil
}

// Get the accessor to the gameserver resource in this environment.
func (target *TargetEnvironment) GetGameServer(ctx context.Context) (*TargetGameServer, error) {
	// If already created, return the instance.
	if target.targetGameServer != nil {
		return target.targetGameServer, nil
	}

	// Get primary Kubernetes client.
	kubeCli, err := target.GetPrimaryKubeClient()
	if err != nil {
		return nil, err
	}

	gameServer, err := target.fetchGameServer(ctx, kubeCli)
	if err != nil {
		return nil, err
	}
	target.targetGameServer = gameServer
	return gameServer, nil
}

// ErrNoGameServer is returned when the environment has no game server deployed.
var ErrNoGameServer = clierrors.New("No game server is deployed in the environment").
	WithSuggestion("Deploy a game server first with 'metaplay deploy server'")

// fetchGameServer reads the gameserver from its CR, the new operator's or the old one's,
// without the cache of GetGameServer. It returns ErrNoGameServer if there is neither.
func (target *TargetEnvironment) fetchGameServer(ctx context.Context, kubeCli *KubeClient) (*TargetGameServer, error) {
	// A cluster has the resource type of only one of the operators: listing the other
	// one's fails with NotFound.
	gameServer, err := target.tryGetGameServerNewCR(ctx, kubeCli)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	if gameServer != nil {
		return gameServer, nil
	}
	gameServer, err = target.tryGetGameServerOldCR(ctx, kubeCli)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	if gameServer == nil {
		return nil, ErrNoGameServer
	}
	return gameServer, nil
}

// Request details about an environment from the StackAPI.
func (target *TargetEnvironment) GetDetails() (*DeploymentSecret, error) {
	return target.getDetails()
}

// Get a short-lived kubeconfig with the access credentials embedded in the kubeconfig file.
func (target *TargetEnvironment) GetKubeConfigWithEmbeddedCredentials() (string, error) {
	log.Debug().Msg("Fetching kubeconfig with embedded secret")
	return target.kubernetesCredentials(false)
}

// Get the Kubernetes credentials in the execcredential format
func (target *TargetEnvironment) GetKubeExecCredential() (*string, error) {
	credentials, err := target.kubernetesCredentials(true)
	return &credentials, err
}

func (target *TargetEnvironment) kubernetesCredentials(exec bool) (string, error) {
	v1, err := target.useTenantV1(context.Background(), "tenantKubernetesCredentials")
	if err != nil {
		return "", err
	}
	if v1 {
		params := &tenantapi.TenantKubernetesCredentialsParams{}
		if exec {
			params.Type = new(tenantapi.Execcredential)
		}
		req, err := tenantapi.NewTenantKubernetesCredentialsRequest("/", target.HumanID, params)
		if err != nil {
			return "", err
		}
		return metahttp.Request[string](target.StackApiClient.WithRepeatableRetries().WithSensitiveResponse(), req.Method, req.URL.RequestURI(), nil, "")
	}
	path := fmt.Sprintf("/v0/credentials/%s/k8s", target.HumanID)
	if exec {
		path += "?type=execcredential"
	}
	return metahttp.Post[string](target.StackApiClient.WithRepeatableRetries().WithSensitiveResponse(), path, nil, "")
}

// ProxyExecCredentialSkew is how much earlier than its access token an exec
// credential for the Kubernetes API proxy reports expiring, so that kubectl
// never presents an expired token. The CLI refreshes on the same boundary.
const ProxyExecCredentialSkew = time.Minute

// NewProxyExecCredential returns the exec credential for a kubeconfig pointing
// at the Kubernetes API proxy: the access token of the session with
// authProvider, refreshed first if it expires within ProxyExecCredentialSkew.
func NewProxyExecCredential(authProvider *auth.AuthProviderConfig) (string, error) {
	// kubectl runs the plugin without a terminal, so a missing session cannot
	// be logged in to here.
	tokenSet, err := auth.LoadAndRefreshTokenSetValidFor(authProvider, ProxyExecCredentialSkew)
	if err != nil {
		return "", err
	}
	if tokenSet == nil {
		return "", clierrors.New("Not logged in").
			WithSuggestion("Run '" + authProvider.LoginCommand() + "' and try again")
	}
	expiresAt, err := auth.AccessTokenExpiresAt(tokenSet)
	if err != nil {
		return "", clierrors.Wrap(err, "Failed to parse access token expiration").
			WithSuggestion("Run '" + authProvider.LoginCommand() + "' to re-authenticate")
	}

	// A token already within the skew, handed on because it could not be
	// refreshed or because tokens live no longer than the skew, is reported
	// with its own expiry. One already past would have kubectl run the plugin
	// again for every request.
	expiry := metav1.NewTime(expiresAt.Add(-ProxyExecCredentialSkew))
	if !expiry.After(time.Now()) {
		expiry = metav1.NewTime(expiresAt)
	}
	payload, err := json.Marshal(clientauthenticationv1beta1.ExecCredential{
		TypeMeta: metav1.TypeMeta{APIVersion: "client.authentication.k8s.io/v1beta1", Kind: "ExecCredential"},
		Status:   &clientauthenticationv1beta1.ExecCredentialStatus{Token: tokenSet.AccessToken, ExpirationTimestamp: &expiry},
	})
	if err != nil {
		return "", clierrors.Wrap(err, "Failed to encode the exec credential")
	}
	return string(payload), nil
}

// ErrKubernetesAPIProxyRefused is wrapped by the errors GetKubeConfigWithExecCredential
// returns when the stack serves the Kubernetes API proxy but a dynamic kubeconfig
// cannot safely point at it. A static kubeconfig carries the stack's own
// credential and is unaffected.
var ErrKubernetesAPIProxyRefused = errors.New("a dynamic kubeconfig cannot use the stack's Kubernetes API proxy")

// GetKubeConfigWithExecCredential returns a kubeconfig that runs the CLI for a
// credential each time kubectl needs one. userID names its user, and is not
// used otherwise. A stack serving the Kubernetes API proxy names a server under
// StackAPI in its kubeconfig, and the CLI then answers kubectl with its own
// access token. Otherwise the CLI asks StackAPI for a credential.
//
// The proxy plugin answers with the default auth provider's token.
// proxyAuthProvider is that provider, if the environment signs in with it, and
// nil otherwise, in which case a stack serving the proxy is refused rather than
// have another provider's token handed to it. The kubeconfig pins the plugin to
// proxyAuthProvider's fingerprint, since which provider is the default depends
// on METAPLAYCLI_AUTH_PROVIDER_FILE where kubectl runs.
func (target *TargetEnvironment) GetKubeConfigWithExecCredential(userID string, proxyAuthProvider *auth.AuthProviderConfig) (string, error) {
	log.Debug().Msgf("Getting the environment's kubeconfig from %s to find its Kubernetes API", target.StackApiBaseURL)
	served, err := target.GetKubeConfigWithEmbeddedCredentials()
	if err != nil {
		return "", err
	}
	server, certificateAuthority, err := kubeconfigCluster(served)
	if err != nil {
		return "", err
	}

	isProxy, err := target.isKubernetesAPIProxy(server)
	if err != nil {
		return "", err
	}
	pluginArgs := []string{"get", "kubernetes-execcredential", target.HumanID}
	if isProxy {
		if proxyAuthProvider == nil {
			return "", fmt.Errorf("%w: the environment uses an auth provider other than the default, whose token the proxy plugin answers with", ErrKubernetesAPIProxyRefused)
		}
		pluginArgs = append(pluginArgs, "--proxy", "--auth-provider-fingerprint", proxyAuthProvider.Fingerprint())
	} else {
		pluginArgs = append(pluginArgs, target.StackApiBaseURL)
	}

	kubeConfig, err := yaml.Marshal(KubeConfig{
		ApiVersion: "v1",
		Clusters: []KubeConfigCluster{
			{
				Cluster: KubeConfigClusterData{
					CertificateAuthorityData: base64.StdEncoding.EncodeToString(certificateAuthority),
					Server:                   server,
				},
				Name: server,
			},
		},
		Contexts: []KubeConfigContext{
			{
				Context: KubeConfigContextData{
					Cluster:   server,
					Namespace: target.HumanID,
					User:      userID,
				},
				Name: target.HumanID,
			},
		},
		CurrentContext: target.HumanID,
		Kind:           "Config",
		Preferences:    make(map[string]any),
		Users: []KubeConfigUser{
			{
				Name: userID,
				User: KubeConfigUserData{
					Exec: KubeConfigUserDataExec{
						Command:         "metaplay",
						Args:            pluginArgs,
						ApiVersion:      "client.authentication.k8s.io/v1beta1",
						InteractiveMode: "Never",
					},
				},
			},
		},
	})
	if err != nil {
		return "", err
	}
	return string(kubeConfig), nil
}

// isKubernetesAPIProxy reports whether server is the Kubernetes API proxy,
// which a stack names under StackAPI's own URL. A server under StackAPI's path
// on another host is refused rather than taken for a cluster: the CLI sends
// its access token only to the StackAPI it already talks to.
func (target *TargetEnvironment) isKubernetesAPIProxy(server string) (bool, error) {
	// The proxy is always named by a full URL. Anything else, such as a bare
	// '10.0.0.1:6443' that kubectl accepts and url.Parse does not, is a
	// cluster's, as the CLI always took it, and its plugin never hands the
	// server the user's token.
	serverURL, err := url.Parse(server)
	if err != nil || serverURL.Host == "" {
		return false, nil
	}
	stackAPIURL, err := url.Parse(target.StackApiBaseURL)
	if err != nil {
		return false, fmt.Errorf("invalid StackAPI base URL %q: %w", target.StackApiBaseURL, err)
	}
	// A base URL spelled with a trailing slash would otherwise demand a double
	// slash, and take the proxy for a cluster.
	if !strings.HasPrefix(serverURL.Path, strings.TrimSuffix(stackAPIURL.Path, "/")+"/") {
		return false, nil
	}
	if serverURL.Scheme != stackAPIURL.Scheme || !sameHostAndPort(serverURL, stackAPIURL) {
		return false, fmt.Errorf("%w: the environment's kubeconfig names StackAPI at %s://%s, but the CLI reached it at %s://%s",
			ErrKubernetesAPIProxyRefused, serverURL.Scheme, serverURL.Host, stackAPIURL.Scheme, stackAPIURL.Host)
	}
	return true, nil
}

// sameHostAndPort reports whether two URLs of one scheme name the same host,
// case-insensitively, and the same port, reading an omitted one as the
// scheme's default.
func sameHostAndPort(a, b *url.URL) bool {
	return strings.EqualFold(a.Hostname(), b.Hostname()) && portOrDefault(a) == portOrDefault(b)
}

func portOrDefault(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch u.Scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

// kubeconfigCluster returns the server and certificate authority a kubeconfig's
// current context names. An absent certificate authority is not an error: a
// server with a publicly trusted certificate needs none.
func kubeconfigCluster(payload string) (string, []byte, error) {
	config, err := clientcmd.Load([]byte(payload))
	if err != nil {
		return "", nil, fmt.Errorf("the environment's kubeconfig does not parse: %w", err)
	}
	kubeContext, ok := config.Contexts[config.CurrentContext]
	if !ok {
		return "", nil, fmt.Errorf("the environment's kubeconfig has no current context %q", config.CurrentContext)
	}
	cluster, ok := config.Clusters[kubeContext.Cluster]
	if !ok || cluster.Server == "" {
		return "", nil, fmt.Errorf("the environment's kubeconfig names no server for its context %q", config.CurrentContext)
	}
	return cluster.Server, cluster.CertificateAuthorityData, nil
}

// Get AWS credentials against the target environment.
// \todo migrate this into StackAPI -- AWS creds should not be given to the client
func (target *TargetEnvironment) GetAWSCredentials() (*AWSCredentials, error) {
	v1, err := target.useTenantV1(context.Background(), "tenantAwsCredentials")
	if err != nil {
		return nil, err
	}
	client := target.StackApiClient.WithRepeatableRetries().WithSensitiveResponse()
	var awsCredentials AWSCredentials
	if v1 {
		req, err := tenantapi.NewTenantAwsCredentialsRequest("/", target.HumanID)
		if err != nil {
			return nil, err
		}
		creds, err := metahttp.Request[tenantapi.AwsCredentials](client, req.Method, req.URL.RequestURI(), nil, "")
		if err != nil {
			return nil, err
		}
		if creds.SessionToken == "" || creds.Expiration.IsZero() {
			return nil, fmt.Errorf("incomplete temporary AWS credentials")
		}
		awsCredentials = AWSCredentials{AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, SessionToken: creds.SessionToken, Expiration: creds.Expiration.Format(time.RFC3339)}
	} else {
		awsCredentials, err = metahttp.Post[AWSCredentials](client, fmt.Sprintf("/v0/credentials/%s/aws", target.HumanID), nil, "")
		if err != nil {
			return nil, err
		}
	}
	if awsCredentials.AccessKeyID == "" {
		return nil, fmt.Errorf("AWS credentials missing AccessKeyId")
	}
	if awsCredentials.SecretAccessKey == "" {
		return nil, fmt.Errorf("AWS credential missing SecretAccessKey")
	}

	awsCredentials.Version = 1

	return &awsCredentials, nil
}

// newAWSConfig creates an AWS config authenticated against the environment.
func (target *TargetEnvironment) newAWSConfig(envDetails *DeploymentSecret) (aws.Config, error) {
	log.Debug().Msg("Get AWS credentials")
	awsCredentials, err := target.GetAWSCredentials()
	if err != nil {
		return aws.Config{}, fmt.Errorf("failed to get AWS credentials: %w", err)
	}

	log.Debug().Msg("Create AWS config")
	return config.LoadDefaultConfig(context.TODO(),
		config.WithRegion(envDetails.Deployment.AwsRegion),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
			return aws.Credentials{
				AccessKeyID:     awsCredentials.AccessKeyID,
				SecretAccessKey: awsCredentials.SecretAccessKey,
				SessionToken:    awsCredentials.SessionToken,
			}, nil
		})),
	)
}

// newECRClient creates an authenticated ECR client for the environment.
func (target *TargetEnvironment) newECRClient(envDetails *DeploymentSecret) (*ecr.Client, error) {
	cfg, err := target.newAWSConfig(envDetails)
	if err != nil {
		return nil, err
	}

	log.Debug().Msg("Create ECR client")
	return ecr.NewFromConfig(cfg), nil
}

// ErrNoStorageCredentials reports that the environment's stack issues no
// credentials for the environment's buckets.
var ErrNoStorageCredentials = errors.New("the environment's stack issues no credentials for its storage")

// storageAccess is how to reach an environment's buckets over the S3 API, on
// AWS S3 or on an S3-compatible service.
type storageAccess struct {
	// Endpoint is the URL of an S3-compatible service, or empty for AWS S3.
	Endpoint string
	// Region signs the requests.
	Region string
	// UsePathStyle addresses a bucket in the URL's path rather than its host
	// name, as many S3-compatible services need.
	UsePathStyle bool
	Credentials  aws.CredentialsProvider
}

// NewS3Client creates an S3 client authenticated against the environment, for
// its buckets. Returns ErrNoStorageCredentials for an environment whose stack
// issues none.
func (target *TargetEnvironment) NewS3Client(envDetails *DeploymentSecret) (*s3.Client, error) {
	access, err := target.getStorageAccess(envDetails)
	if err != nil {
		return nil, err
	}
	return newS3Client(access)
}

// getStorageAccess asks the stack for access to the environment's buckets.
// Stacks issue it only for buckets on AWS S3 for now, as the credentials of
// the environment's gameserver-admin role, and answer 404 elsewhere.
func (target *TargetEnvironment) getStorageAccess(envDetails *DeploymentSecret) (*storageAccess, error) {
	if envDetails.Deployment.AwsRegion == "" {
		return nil, ErrNoStorageCredentials
	}
	credentials, err := target.GetAWSCredentials()
	if isHTTPNotFound(err) {
		return nil, ErrNoStorageCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get storage credentials: %w", err)
	}
	return &storageAccess{
		Region: envDetails.Deployment.AwsRegion,
		Credentials: aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
			return aws.Credentials{
				AccessKeyID:     credentials.AccessKeyID,
				SecretAccessKey: credentials.SecretAccessKey,
				SessionToken:    credentials.SessionToken,
			}, nil
		}),
	}, nil
}

// newS3Client creates an S3 client from the access to an environment's buckets.
func newS3Client(access *storageAccess) (*s3.Client, error) {
	cfg, err := config.LoadDefaultConfig(context.TODO(),
		config.WithRegion(access.Region),
		config.WithCredentialsProvider(access.Credentials),
	)
	if err != nil {
		return nil, err
	}

	log.Debug().Msg("Create S3 client")
	return s3.NewFromConfig(cfg, func(o *s3.Options) {
		if access.Endpoint != "" {
			o.BaseEndpoint = aws.String(access.Endpoint)
			o.UsePathStyle = access.UsePathStyle
			// S3-compatible services do not all take the checksums AWS S3 does,
			// so send and check them only where an operation requires them.
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	}), nil
}

// ecrDockerCredentials gets a docker login for ECR from its control plane, and
// when the token it is made of expires, where ECR says.
func ecrDockerCredentials(client *ecr.Client) (*DockerCredentials, *time.Time, error) {
	// Fetch the ECR docker authentication token
	log.Debug().Msg("Fetch ECR login credentials from AWS")
	response, err := client.GetAuthorizationToken(context.TODO(), &ecr.GetAuthorizationTokenInput{})
	if err != nil {
		return nil, nil, err
	}

	if len(response.AuthorizationData) == 0 ||
		response.AuthorizationData[0].AuthorizationToken == nil ||
		response.AuthorizationData[0].ProxyEndpoint == nil {
		return nil, nil, errors.New("received an empty authorization token response for ECR repository")
	}

	// Parse username and password from the response (separated by a ':')
	log.Debug().Msg("Parse ECR response")
	registryURL := *response.AuthorizationData[0].ProxyEndpoint
	authorization64 := *response.AuthorizationData[0].AuthorizationToken
	decoded, err := base64.StdEncoding.DecodeString(authorization64)
	if err != nil {
		return nil, nil, err
	}

	authorization := string(decoded)
	username, password, ok := strings.Cut(authorization, ":")
	if !ok {
		return nil, nil, errors.New("failed to parse authorization token")
	}

	log.Debug().Msgf("ECR: username=%s, proxyEndpoint=%s", username, registryURL)

	return &DockerCredentials{
		Username:    username,
		Password:    password,
		RegistryURL: registryURL,
	}, response.AuthorizationData[0].ExpiresAt, nil
}
