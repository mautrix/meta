package types

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"strconv"
)

type MercuryUploadResponse struct {
	Raw json.RawMessage `json:"-"`

	ErrorResponse
	Ar       int           `json:"__ar,omitempty"`
	Payload  MediaPayloads `json:"payload,omitempty"`
	Hsrp     Hsrp          `json:"hsrp,omitempty"`
	Lid      string        `json:"lid,omitempty"`
	Redirect string        `json:"redirect,omitempty"`
}

type StringOrInt int64

const maxSafeIntInFloat64 = 1<<53 - 1
const minSafeIntInFloat64 = -maxSafeIntInFloat64

func (soi *StringOrInt) MarshalJSONTo(enc *jsontext.Encoder) error {
	if *soi > maxSafeIntInFloat64 || *soi < minSafeIntInFloat64 {
		return enc.WriteToken(jsontext.String(strconv.FormatInt(int64(*soi), 10)))
	}
	return enc.WriteToken(jsontext.Int(int64(*soi)))
}

func (soi *StringOrInt) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	} else if tok.Kind() == jsontext.KindNull {
		*soi = 0
		return nil
	}
	val, err := strconv.ParseInt(tok.String(), 10, 64)
	if err != nil {
		return err
	}
	*(*int64)(soi) = val
	return nil
}

type StringOrNumber string

func (son *StringOrNumber) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	switch tok.Kind() {
	case jsontext.KindString, jsontext.KindNumber:
		*son = StringOrNumber(tok.String())
	case jsontext.KindNull:
	default:
		return fmt.Errorf("unexpected %s for string or number", tok.Kind())
	}
	return nil
}

type BoolOrInt bool

func (boi *BoolOrInt) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	switch tok.Kind() {
	case jsontext.KindTrue, jsontext.KindFalse:
		*boi = BoolOrInt(tok.Bool())
	case jsontext.KindNumber:
		val, err := strconv.ParseInt(tok.String(), 10, 64)
		if err != nil {
			return err
		}
		*boi = val != 0
	case jsontext.KindNull:
	default:
		return fmt.Errorf("unexpected %s for bool or int", tok.Kind())
	}
	return nil
}

type FileMetadata struct {
	FileID       StringOrInt `json:"file_id,omitempty"`
	AudioID      StringOrInt `json:"audio_id,omitempty"`
	VideoID      StringOrInt `json:"video_id,omitempty"`
	ImageID      StringOrInt `json:"image_id,omitempty"`
	GifID        StringOrInt `json:"gif_id,omitempty"`
	Filename     string      `json:"filename,omitempty"`
	Filetype     string      `json:"filetype,omitempty"`
	Src          string      `json:"src,omitempty"`
	ThumbnailSrc string      `json:"thumbnail_src,omitempty"`
}

func (vid *FileMetadata) GetFbId() int64 {
	if vid.VideoID != 0 {
		return int64(vid.VideoID)
	} else if vid.AudioID != 0 {
		return int64(vid.AudioID)
	} else if vid.ImageID != 0 {
		return int64(vid.ImageID)
	} else if vid.GifID != 0 {
		return int64(vid.GifID)
	} else if vid.FileID != 0 {
		return int64(vid.FileID)
	}
	return 0
}

/*
Metadata returns a map (object) for a video like this:

	"metadata": {
		"0": {
			"video_id": 0,
			"filename": "",
			"filetype": "",
			"thumbnail_src": ""
	}

and for an image it returns a slice/array like this:

	"metadata": [{
		"image_id": ,
		"filename": "",
		"filetype": "",
		"src": "",
		"fbid": 0
	}]

So you will have to use type assertion to handle these cases seperately.
*/
type MediaPayloads struct {
	UploadID     any             `json:"uploadID,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
	RealMetadata *FileMetadata   `json:"-"`
}

type Hblp struct {
	Consistency Consistency `json:"consistency,omitempty"`
}

type Hsrp struct {
	Hblp Hblp `json:"hblp,omitempty"`
}
