package hold

type Hold struct {
	Reason string

	Waiting bool

	Own string
}

func Safe(reason string) Hold { return Hold{Reason: reason} }

func (h Hold) HostOwned() Hold {
	return Hold{Reason: h.Own, Waiting: h.Waiting, Own: h.Own}
}

func (h Hold) Name() string {
	if h.Waiting {
		return "DEGRADED"
	}
	return "SAFE"
}

const While = "while this start waits for Ring 5, which it asks for again by itself"
