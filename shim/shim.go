// Package shim exposes the KiviDB Terraform provider to the Pulumi bridge.
//
// The provider itself lives in internal/provider, which other modules cannot
// import. This package is the one exported entry point, for the Pulumi bridge
// (github.com/kividbio/pulumi-kividb); it is not a stable API for anything else
// and may change with any release.
package shim

import (
	tfprovider "github.com/hashicorp/terraform-plugin-framework/provider"

	"github.com/kividbio/terraform-provider-kividb/internal/provider"
)

// NewProvider returns the KiviDB Plugin Framework provider at the given version.
func NewProvider(version string) tfprovider.Provider {
	return provider.New(version)()
}
