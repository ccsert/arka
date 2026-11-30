package spi

import (
	"strconv"
	"strings"
)

// DistributionResource is the protocol driver's interpretation of a request path.
type DistributionResource struct {
	Image  string
	Upload bool
}

func DistributionBearerChallenge(origin, scope string) string {
	realm := strings.TrimRight(strings.TrimSpace(origin), "/") + "/v2/token"
	challenge := "Bearer realm=" + strconv.Quote(realm) + `,service="arka"`
	if scope != "" {
		challenge += ",scope=" + strconv.Quote(scope)
	}
	return challenge
}

// DistributionRepositoryScope names the image as it appears to the client.
func DistributionRepositoryScope(repoPrefix, image, action string) string {
	if image == "" {
		return ""
	}
	if repoPrefix != "" {
		image = repoPrefix + "/" + image
	}
	return "repository:" + image + ":" + action
}
