package spec

// Custom pages expose only a same-origin, role-checked route to navigators.
type SiteLink struct {
	Name      string `json:"name"`
	Icon      string `json:"icon"`
	Path      string `json:"path"`
	NewWindow bool   `json:"new_window,omitempty"`
}
