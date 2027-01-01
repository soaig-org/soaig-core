package marketplace

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"

	"github.com/soaig-org/soaig-core/internal/config"
)

// maxLogoSize keeps the list of the plugins light: it holds every logo.
const maxLogoSize = 16 << 10

const svgNamespace = "http://www.w3.org/2000/svg"

// checkPresentation refuses what the portal could not show of a plugin.
func checkPresentation(manifest *config.Manifest, logo []byte) error {
	for field, value := range map[string]string{"issues": manifest.Issues, "source": manifest.Source} {
		if value != "" && !isSecureAddress(value) {
			return fmt.Errorf("plugin.yaml: %s must be an address that starts with https://, not %q", field, value)
		}
	}
	if logo == nil {
		return nil
	}
	if len(logo) > maxLogoSize {
		return fmt.Errorf("%s is larger than %d KiB", config.LogoFile, maxLogoSize>>10)
	}
	if !isSVG(logo) {
		return errors.New(config.LogoFile + " is not an SVG image, or lacks its namespace")
	}
	return nil
}

func isSecureAddress(value string) bool {
	address, err := url.Parse(value)
	return err == nil && address.Scheme == "https" && address.Host != ""
}

func isSVG(content []byte) bool {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		if root, ok := token.(xml.StartElement); ok {
			return root.Name == xml.Name{Space: svgNamespace, Local: "svg"}
		}
	}
}
