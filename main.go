package main

import (
	"context"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/barknode/terraform-provider-barknode/internal/provider"
)

var version = "dev"

func main() {
	err := providerserver.Serve(context.Background(), provider.NewWithVersion(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/barknode/barknode",
	})
	if err != nil {
		log.Fatal(err)
	}
}
