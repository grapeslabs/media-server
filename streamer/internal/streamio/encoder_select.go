package streamio

import "github.com/asticode/go-astiav"

func FindPreferredEncoder(codecID astiav.CodecID) *astiav.Codec {
	for _, name := range PreferredEncoderNames(codecID) {
		if enc := astiav.FindEncoderByName(name); enc != nil {
			return enc
		}
	}
	return astiav.FindEncoder(codecID)
}

func PreferredEncoderNames(codecID astiav.CodecID) []string {
	switch codecID {
	case astiav.CodecIDH264:
		return []string{"libx264"}
	case astiav.CodecIDHevc:
		return []string{"libx265"}
	case astiav.CodecIDAac:
		return []string{"libfdk_aac", "aac"}
	case astiav.CodecIDOpus:
		return []string{"libopus"}
	default:
		return nil
	}
}
