package connectors

import "time"

// webhookExtras is what a gateway may send along with the words.
type webhookExtras struct {
	Files []struct {
		Name string `json:"name"`
		Data []byte `json:"data"` // base64
	} `json:"files"`
	Context []struct {
		Sender string `json:"sender"`
		Name   string `json:"name"`
		Text   string `json:"text"`
	} `json:"context"`
}

// bodyLimit leaves room for files in base64, unless they are not read.
func (w *webhook) bodyLimit() int64 {
	if !w.cfg.ReadFiles {
		return 256 << 10
	}
	return maxFilesBytes*4/3 + 1<<20
}

func (x webhookExtras) addTo(m *message) {
	for _, f := range x.Files {
		m.attach = append(m.attach, attachment{Name: f.Name, Size: int64(len(f.Data)), data: append([]byte{}, f.Data...)})
	}
	m.Files = len(m.attach) > 0
	for _, v := range x.Context {
		m.past = append(m.past, Line{Sender: v.Sender, Name: v.Name, Text: v.Text})
	}
	m.called, m.At = len(m.past) > 0, time.Now()
}
