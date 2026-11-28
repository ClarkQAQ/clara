package wechat

import "encoding/json"

// The shapes the iLink protocol carries. Field names are the ones on the wire;
// only the fields this adapter reads or writes are here.

// qrCodeResponse is the answer of get_bot_qrcode.
type qrCodeResponse struct {
	QRCode string `json:"qrcode"`
	// QRCodeLink is a landing page the person opens with WeChat; it has to be
	// drawn as a QR image by whoever shows it — it is not a picture.
	QRCodeLink string `json:"qrcode_img_content"`
}

// qrStatusResponse is the answer of get_qrcode_status. Status walks wait →
// scaned → confirmed, or expired; need_verifycode asks for a pairing code.
type qrStatusResponse struct {
	Status       string `json:"status"`
	BotToken     string `json:"bot_token"`
	BotID        string `json:"ilink_bot_id"`
	UserID       string `json:"ilink_user_id"`
	BaseURL      string `json:"baseurl"`
	RedirectHost string `json:"redirect_host"`
}

// getUpdatesResponse is the answer of getupdates. The buffer is an opaque
// cursor: the next poll carries it so a message is delivered once.
type getUpdatesResponse struct {
	Ret           int               `json:"ret"`
	Msgs          []json.RawMessage `json:"msgs"`
	GetUpdatesBuf string            `json:"get_updates_buf"`
}

// wireMessage is one message of the long poll.
type wireMessage struct {
	Seq          int64         `json:"seq"`
	MessageID    json.Number   `json:"message_id"`
	FromUserID   string        `json:"from_user_id"`
	ToUserID     string        `json:"to_user_id"`
	CreateTimeMs int64         `json:"create_time_ms"`
	MessageType  int           `json:"message_type"`
	ContextToken string        `json:"context_token"`
	ItemList     []messageItem `json:"item_list"`
}

// messageItem is one piece of a message.
type messageItem struct {
	Type      int         `json:"type"`
	TextItem  *textItem   `json:"text_item,omitempty"`
	ImageItem *imageItem  `json:"image_item,omitempty"`
	VoiceItem *voiceItem  `json:"voice_item,omitempty"`
	FileItem  *fileItem   `json:"file_item,omitempty"`
	VideoItem *videoItem  `json:"video_item,omitempty"`
	RefMsg    *refMessage `json:"ref_msg,omitempty"`
}

type textItem struct {
	Text string `json:"text"`
}

// cdnMedia references one encrypted file on the WeChat CDN.
type cdnMedia struct {
	EncryptQueryParam string `json:"encrypt_query_param"`
	AESKey            string `json:"aes_key"`
	// EncryptType says how the bytes on the CDN were encrypted, which the
	// client needs to draw what it downloads. It is 1 for the AES-128-ECB this
	// protocol uses, and a reference without it is a picture nobody sees.
	EncryptType int `json:"encrypt_type"`
}

type imageItem struct {
	Media  *cdnMedia `json:"media"`
	AESKey string    `json:"aeskey"`
	URL    string    `json:"url"`
}

type voiceItem struct {
	Media         *cdnMedia `json:"media"`
	EncodeType    int       `json:"encode_type,omitempty"`
	BitsPerSample int       `json:"bits_per_sample,omitempty"`
	SampleRate    int       `json:"sample_rate,omitempty"`
	Text          string    `json:"text,omitempty"`
	Playtime      int       `json:"playtime"`
}

type fileItem struct {
	Media    *cdnMedia `json:"media"`
	FileName string    `json:"file_name"`
	Len      string    `json:"len"`
}

type videoItem struct {
	Media      *cdnMedia `json:"media"`
	PlayLength int       `json:"play_length"`
}

// refMessage is the message one message answers.
type refMessage struct {
	Title       string       `json:"title,omitempty"`
	MessageItem *messageItem `json:"message_item,omitempty"`
	ServerID    string       `json:"svr_id,omitempty"`
}

// outgoingMessage is one message this bot sends.
type outgoingMessage struct {
	FromUserID   string         `json:"from_user_id"`
	ToUserID     string         `json:"to_user_id"`
	ClientID     string         `json:"client_id"`
	MessageType  int            `json:"message_type"`
	MessageState int            `json:"message_state"`
	ContextToken string         `json:"context_token"`
	ItemList     []outgoingItem `json:"item_list"`
}

// outgoingItem is one piece of an outgoing message. Only the fields of the item
// types this adapter sends are here.
type outgoingItem struct {
	Type      int            `json:"type"`
	TextItem  *textItem      `json:"text_item,omitempty"`
	ImageItem *outgoingImage `json:"image_item,omitempty"`
	VoiceItem *voiceItem     `json:"voice_item,omitempty"`
	FileItem  *outgoingFile  `json:"file_item,omitempty"`
	RefMsg    *refMessage    `json:"ref_msg,omitempty"`
}

type outgoingImage struct {
	Media   cdnMedia `json:"media"`
	MidSize int      `json:"mid_size"`
}

type outgoingFile struct {
	Media    cdnMedia `json:"media"`
	FileName string   `json:"file_name"`
	Len      string   `json:"len"`
}

// uploadRequest asks the server for the CDN parameters of one upload.
type uploadRequest struct {
	FileKey    string
	MediaType  int
	ToUserID   string
	RawSize    int
	RawFileMD5 string
	FileSize   int
	AESKey     string
}

// uploadResponse answers with the query parameter of the upload.
type uploadResponse struct {
	UploadParam   string `json:"upload_param"`
	UploadFullURL string `json:"upload_full_url"`
}

// credentials are what a sign in saves: the bot token and where the deployment
// that owns it lives.
type credentials struct {
	Token     string `json:"token"`
	BaseURL   string `json:"baseurl"`
	AccountID string `json:"ilink_bot_id"`
	UserID    string `json:"ilink_user_id"`
	SavedAt   string `json:"saved_at"`
}
