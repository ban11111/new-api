package aiand

import "github.com/QuantumNous/new-api/relay/channel/newapi"

// AIand serves Chat Completions, Responses and Messages in their native
// formats and lists the models available to each key at /v1/models.
type Adaptor struct {
	newapi.Adaptor
}

func (a *Adaptor) GetChannelName() string {
	return "aiand"
}
