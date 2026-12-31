package spec

// Negotiated separately from updates-v1. No URL, path, credential or
// administrator-provided verification key is sent in a maintenance action.
const DeliveryFeature = "update-delivery-v1"

type DownloadProgress struct {
	ID       string `json:"id"`
	Arch     string `json:"arch"`
	Image    bool   `json:"image,omitempty"`
	Source   string `json:"source"`
	Phase    string `json:"phase"`
	Bytes    int64  `json:"bytes,omitempty"`
	Total    int64  `json:"total,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

func (p DownloadProgress) Valid() bool {
	if p.ID == "" || len(p.ID) > 80 || p.Bytes < 0 || p.Total < 0 || p.Bytes > 256<<20 || p.Total > 256<<20 || p.Total > 0 && p.Bytes > p.Total {
		return false
	}
	switch p.Arch {
	case "amd64", "arm64", "armv7":
	default:
		return false
	}
	switch p.Source {
	case "local", "cache", "mirror", "panel", "panel-fill", "github", "previous", "host":
	default:
		return false
	}
	switch p.Phase {
	case "check", "fetch", "verify", "ready", "failed", "switch":
	default:
		return false
	}
	switch p.Fallback {
	case "", "cache", "mirror", "panel", "panel-fill", "github":
		return true
	}
	return false
}
