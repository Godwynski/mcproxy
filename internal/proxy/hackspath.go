package proxy

// HacksPath is where module settings are saved; presets and the job history live beside it.
func (p *Proxy) HacksPath() string { return p.hacksConfigPath() }
