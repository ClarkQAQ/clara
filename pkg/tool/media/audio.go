package media

const (
	SpeechName = "clara__speech__generate"
	ASRName    = "clara__speech__recognize"
)

type SpeechInput struct {
	Text  string `json:"text" minLength:"1"`
	Voice string `json:"voice,omitempty" description:"Configured voice alias."`
}

type ASRInput struct {
	Path string `json:"path" description:"Path of a WAV or Ogg Opus recording."`
}
