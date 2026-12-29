package spec

// Generation increases monotonically across failed changes and compensations.
type Assignment struct {
	Operation  string     `json:"operation"`
	Generation int64      `json:"generation"`
	Revision   int64      `json:"revision"`
	Listeners  []Listener `json:"listeners"`
}
type Enrollment struct {
	ID    string `json:"id"`
	Token string `json:"token"`
	CSR   []byte `json:"csr"`
}
type Batch struct {
	ID    string  `json:"id"`
	Usage []Usage `json:"usage"`
}
type Report struct {
	Operation string     `json:"operation"`
	Status    NodeStatus `json:"status"`
	Applied   int64      `json:"applied"`
	Rejected  int64      `json:"rejected"`
	Batch     *Batch     `json:"batch,omitempty"`
}
type Reply struct {
	Target     *Assignment `json:"target,omitempty"`
	Interfaces []string    `json:"interfaces"`
	Ack        string      `json:"ack,omitempty"`
}
