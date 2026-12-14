package azure

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

type clientConfig struct {
	subscription, tenant, client, secret string
	cloud                                cloud.Configuration
}

func (cfg clientConfig) credential() (azcore.TokenCredential, error) {
	options := azcore.ClientOptions{Cloud: cfg.cloud}
	if cfg.secret != "" {
		if cfg.tenant == "" || cfg.client == "" {
			return nil, fmt.Errorf("secret requires both tenant and client")
		}
		return azidentity.NewClientSecretCredential(cfg.tenant, cfg.client, cfg.secret,
			&azidentity.ClientSecretCredentialOptions{ClientOptions: options})
	}

	// Leave ID unset for the system-assigned identity. An empty ClientID
	// still selects a user-assigned identity in the SDK.
	opts := &azidentity.ManagedIdentityCredentialOptions{ClientOptions: options}
	if cfg.client != "" {
		opts.ID = azidentity.ClientID(cfg.client)
	}
	return azidentity.NewManagedIdentityCredential(opts)
}

// azureCloud preserves the environment names accepted by go-autorest.
func azureCloud(name string) (cloud.Configuration, error) {
	switch strings.ToUpper(name) {
	case "AZURECLOUD", "AZUREPUBLICCLOUD":
		return cloud.AzurePublic, nil
	case "AZURECHINACLOUD":
		return cloud.AzureChina, nil
	case "AZUREUSGOVERNMENT", "AZUREUSGOVERNMENTCLOUD":
		return cloud.AzureGovernment, nil
	case "AZUREGERMANCLOUD":
		return customCloud("https://login.microsoftonline.de/", "https://management.microsoftazure.de/"), nil
	case "AZURESTACKCLOUD":
		path := os.Getenv("AZURE_ENVIRONMENT_FILEPATH")
		if path == "" {
			return cloud.Configuration{}, fmt.Errorf("AZURE_ENVIRONMENT_FILEPATH is required for Azure Stack")
		}
		data, err := os.ReadFile(path) // #nosec G703 -- the operator specifies this configuration file in the process environment.
		if err != nil {
			return cloud.Configuration{}, err
		}
		var env struct {
			ActiveDirectoryEndpoint string
			ResourceManagerEndpoint string
			TokenAudience           string
		}
		if err := json.Unmarshal(data, &env); err != nil {
			return cloud.Configuration{}, err
		}
		if env.ActiveDirectoryEndpoint == "" || env.ResourceManagerEndpoint == "" {
			return cloud.Configuration{}, fmt.Errorf("missing Active Directory or Resource Manager endpoint")
		}
		cfg := customCloud(env.ActiveDirectoryEndpoint, env.ResourceManagerEndpoint)
		if env.TokenAudience != "" {
			rm := cfg.Services[cloud.ResourceManager]
			rm.Audience = env.TokenAudience
			cfg.Services[cloud.ResourceManager] = rm
		}
		return cfg, nil
	default:
		return cloud.Configuration{}, fmt.Errorf("unknown Azure environment %q", name)
	}
}

func customCloud(authority, endpoint string) cloud.Configuration {
	return cloud.Configuration{
		ActiveDirectoryAuthorityHost: authority,
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: strings.TrimSuffix(endpoint, "/"), Audience: endpoint},
		},
	}
}
