package livespeed

// InboundSpeed is what one inbound passes right now.
type InboundSpeed struct {
	Id       int    `json:"id" example:"3"`
	Tag      string `json:"tag" example:"inbound-443"`
	Remark   string `json:"remark" example:"Germany"`
	Protocol string `json:"protocol" example:"vless"`
	// NodeId is the node that serves the inbound, absent for this server.
	NodeId *int  `json:"nodeId,omitempty" example:"2"`
	Up     int64 `json:"up" example:"125000"`
	Down   int64 `json:"down" example:"1250000"`
}

// UserSpeed is what one user moves right now over all protocols and servers; Engines splits it by
// xray, wireguard, openvpn, l2tp, tuic, mtproto and amneziawg.
type UserSpeed struct {
	Email   string           `json:"email" example:"user1"`
	Up      int64            `json:"up" example:"125000"`
	Down    int64            `json:"down" example:"1250000"`
	Engines map[string]Speed `json:"engines,omitempty"`
}

// LiveReport is the live speed of everything the caller may see, in bytes per second. An inbound that
// stands still is listed with zeros, a user that does is left out.
type LiveReport struct {
	// At is when the speeds were taken, in Unix milliseconds.
	At int64 `json:"at" example:"1766534400000"`
	// IntervalMs is how often they are taken while somebody looks.
	IntervalMs int64          `json:"intervalMs" example:"2000"`
	Total      *Speed         `json:"total,omitempty"`
	Inbounds   []InboundSpeed `json:"inbounds,omitempty"`
	Users      []UserSpeed    `json:"users"`
}
