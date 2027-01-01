package control

import "github.com/Loong1996/HopAxis/v2/internal/spec"

// An absent mode is the original fixed-destination, manually selected port
// grant. New modes require explicit opt-ins for every additional capability.
type ixOptions struct {
	MaxIPs        int `json:"max_ips"`
	ChangeSeconds int `json:"change_seconds"`
}
type selfGrant struct {
	IX                *ixOptions          `json:"ix,omitempty"`
	Enabled           bool                `json:"enabled"`
	Limit             int                 `json:"limit"`
	First             int                 `json:"first"`
	Last              int                 `json:"last"`
	Templates         []selfOption        `json:"templates"`
	Destinations      []selfOption        `json:"destinations"`
	DestinationMode   string              `json:"destination_mode,omitempty"`
	Manual            bool                `json:"manual,omitempty"`
	Auto              bool                `json:"auto,omitempty"`
	Random            bool                `json:"random,omitempty"`
	Protocols         []string            `json:"protocols,omitempty"`
	TargetGroup       string              `json:"target_access_group,omitempty"`
	AddressMode       string              `json:"address_mode,omitempty"`
	Addresses         []string            `json:"addresses,omitempty"`
	TargetPorts       string              `json:"target_ports,omitempty"`
	Domains           []string            `json:"domains,omitempty"`
	MaxTargets        int                 `json:"max_targets,omitempty"`
	Restrictions      []selfRestriction   `json:"restrictions,omitempty"`
	AllowProxy        bool                `json:"allow_proxy,omitempty"`
	AllowTest         bool                `json:"allow_test,omitempty"`
	AllowLookingGlass bool                `json:"allow_looking_glass,omitempty"`
	ExpiresAt         string              `json:"expires_at,omitempty"`
	Up                int                 `json:"up,omitempty"`
	Down              int                 `json:"down,omitempty"`
	Limits            *spec.ServiceLimits `json:"limits,omitempty"`
}

// Optional template restrictions only narrow the account grant.
type selfRestriction struct {
	Template  string   `json:"template"`
	Addresses []string `json:"addresses,omitempty"`
	Ports     string   `json:"ports,omitempty"`
	Protocols []string `json:"protocols,omitempty"`
}

type selfTarget struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type selfTargets struct {
	Version  int          `json:"version"`
	Strategy string       `json:"strategy"`
	Items    []selfTarget `json:"items"`
}

type selfCommand struct {
	Fronts      []string          `json:"fronts,omitempty"`
	DisplayDate string            `json:"display_date,omitempty"`
	Reset       *selfReset        `json:"reset,omitempty"`
	Batch       *selfBatch        `json:"batch,omitempty"`
	Group       *selfGroupCommand `json:"group,omitempty"`
	Layout      *selfLayout       `json:"layout,omitempty"`

	Metered         *selfMeterRequest `json:"metered,omitempty"`
	Managed         *selfManaged      `json:"managed,omitempty"`
	Account         string            `json:"account"`
	Action          string            `json:"action"`
	Version         int64             `json:"version"`
	Revision        int64             `json:"revision"`
	ID              string            `json:"id,omitempty"`
	Key             string            `json:"key,omitempty"`
	Source          string            `json:"source,omitempty"`
	Name            string            `json:"name,omitempty"`
	Template        string            `json:"template,omitempty"`
	Destination     string            `json:"destination,omitempty"`
	DestinationMode string            `json:"destination_mode,omitempty"`
	TargetHost      string            `json:"target_host,omitempty"`
	TargetPort      int               `json:"target_port,omitempty"`
	Targets         *selfTargets      `json:"targets,omitempty"`
	Port            int               `json:"port,omitempty"`
	Auto            bool              `json:"auto,omitempty"`
	Random          bool              `json:"random,omitempty"`
	Ticket          string            `json:"ticket,omitempty"`
	ListenFamily    *string           `json:"listen_family,omitempty"`
	TargetFamily    *string           `json:"target_family,omitempty"`
	Protocol        string            `json:"protocol,omitempty"`
	Proxy           string            `json:"proxy,omitempty"`
	Grant           *selfGrant        `json:"grant,omitempty"`
	Preview         bool              `json:"preview,omitempty"`
}
