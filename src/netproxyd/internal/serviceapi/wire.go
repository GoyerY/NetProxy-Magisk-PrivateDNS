package serviceapi

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

type wireCodec struct{}

func (wireCodec) Marshal(value any) ([]byte, error) {
	var output []byte
	switch message := value.(type) {
	case *emptyMessage:
		return nil, nil
	case *modeRequest:
		output = appendString(output, 3, message.Mode)
	case *selectOutboundRequest:
		output = appendString(output, 1, message.Group)
		output = appendString(output, 2, message.Outbound)
	case *closeConnectionRequest:
		output = appendString(output, 1, message.ID)
	case *urlTestRequest:
		output = appendString(output, 1, message.Outbound)
	case *statusRequest:
		output = appendVarint(output, 1, uint64(message.Interval))
	default:
		return nil, fmt.Errorf("unsupported Service API request %T", value)
	}
	return output, nil
}

func (wireCodec) Unmarshal(content []byte, value any) error {
	switch message := value.(type) {
	case *emptyMessage:
		return nil
	case *versionResponse:
		return decodeVersion(content, message)
	case *startedAtResponse:
		return decodeStartedAt(content, message)
	case *statusResponse:
		return decodeStatus(content, message)
	case *modeStatusResponse:
		return decodeMode(content, message)
	case *groupsResponse:
		return decodeGroups(content, message)
	case *outboundsResponse:
		return decodeOutbounds(content, message)
	default:
		return fmt.Errorf("unsupported Service API response %T", value)
	}
}

func appendString(output []byte, number protowire.Number, value string) []byte {
	if value == "" {
		return output
	}
	output = protowire.AppendTag(output, number, protowire.BytesType)
	return protowire.AppendString(output, value)
}

func appendVarint(output []byte, number protowire.Number, value uint64) []byte {
	output = protowire.AppendTag(output, number, protowire.VarintType)
	return protowire.AppendVarint(output, value)
}

func consumeFields(content []byte, handle func(protowire.Number, protowire.Type, []byte) (int, error)) error {
	for len(content) > 0 {
		number, wireType, tagLength := protowire.ConsumeTag(content)
		if tagLength < 0 {
			return protowire.ParseError(tagLength)
		}
		content = content[tagLength:]
		fieldLength, err := handle(number, wireType, content)
		if err != nil {
			return err
		}
		if fieldLength == 0 {
			fieldLength = protowire.ConsumeFieldValue(number, wireType, content)
			if fieldLength < 0 {
				return protowire.ParseError(fieldLength)
			}
		}
		content = content[fieldLength:]
	}
	return nil
}

func consumeString(content []byte, wireType protowire.Type) (string, int, error) {
	if wireType != protowire.BytesType {
		return "", 0, errors.New("invalid protobuf string wire type")
	}
	value, length := protowire.ConsumeString(content)
	if length < 0 {
		return "", 0, protowire.ParseError(length)
	}
	return value, length, nil
}

func consumeVarint(content []byte, wireType protowire.Type) (uint64, int, error) {
	if wireType != protowire.VarintType {
		return 0, 0, errors.New("invalid protobuf varint wire type")
	}
	value, length := protowire.ConsumeVarint(content)
	if length < 0 {
		return 0, 0, protowire.ParseError(length)
	}
	return value, length, nil
}

func consumeBytes(content []byte, wireType protowire.Type) ([]byte, int, error) {
	if wireType != protowire.BytesType {
		return nil, 0, errors.New("invalid protobuf bytes wire type")
	}
	value, length := protowire.ConsumeBytes(content)
	if length < 0 {
		return nil, 0, protowire.ParseError(length)
	}
	return value, length, nil
}

func decodeVersion(content []byte, message *versionResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		switch number {
		case 1:
			value, length, err := consumeString(field, wireType)
			message.Version = value
			return length, err
		case 2:
			value, length, err := consumeVarint(field, wireType)
			message.APIVersion = int32(value)
			return length, err
		default:
			return 0, nil
		}
	})
}

func decodeStartedAt(content []byte, message *startedAtResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		if number != 1 {
			return 0, nil
		}
		value, length, err := consumeVarint(field, wireType)
		message.UnixMilli = int64(value)
		return length, err
	})
}

func decodeStatus(content []byte, message *statusResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		if number < 1 || number > 9 {
			return 0, nil
		}
		value, length, err := consumeVarint(field, wireType)
		if err != nil {
			return length, err
		}
		switch number {
		case 1:
			message.Memory = value
		case 2:
			message.Goroutines = int32(value)
		case 3:
			message.ConnectionsIn = int32(value)
		case 4:
			message.ConnectionsOut = int32(value)
		case 5:
			message.TrafficAvailable = value != 0
		case 6:
			message.Uplink = int64(value)
		case 7:
			message.Downlink = int64(value)
		case 8:
			message.UplinkTotal = int64(value)
		case 9:
			message.DownlinkTotal = int64(value)
		}
		return length, nil
	})
}

func decodeMode(content []byte, message *modeStatusResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		if number != 1 && number != 2 {
			return 0, nil
		}
		value, length, err := consumeString(field, wireType)
		if err != nil {
			return length, err
		}
		switch number {
		case 1:
			message.Available = append(message.Available, value)
		case 2:
			message.Current = value
		}
		return length, nil
	})
}

func decodeGroups(content []byte, message *groupsResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		if number != 1 {
			return 0, nil
		}
		value, length, err := consumeBytes(field, wireType)
		if err != nil {
			return length, err
		}
		var group Group
		if err = decodeGroup(value, &group); err != nil {
			return length, err
		}
		message.Groups = append(message.Groups, group)
		return length, nil
	})
}

func decodeOutbounds(content []byte, message *outboundsResponse) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		if number != 1 {
			return 0, nil
		}
		value, length, err := consumeBytes(field, wireType)
		if err != nil {
			return length, err
		}
		var item GroupItem
		if err = decodeGroupItem(value, &item); err != nil {
			return length, err
		}
		message.Outbounds = append(message.Outbounds, item)
		return length, nil
	})
}

func decodeGroup(content []byte, message *Group) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		switch number {
		case 1, 2, 4:
			value, length, err := consumeString(field, wireType)
			if number == 1 {
				message.Tag = value
			} else if number == 2 {
				message.Type = value
			} else {
				message.Selected = value
			}
			return length, err
		case 3, 5:
			value, length, err := consumeVarint(field, wireType)
			if number == 3 {
				message.Selectable = value != 0
			} else {
				message.Expanded = value != 0
			}
			return length, err
		case 6:
			value, length, err := consumeBytes(field, wireType)
			if err != nil {
				return length, err
			}
			var item GroupItem
			if err = decodeGroupItem(value, &item); err != nil {
				return length, err
			}
			message.Items = append(message.Items, item)
			return length, nil
		default:
			return 0, nil
		}
	})
}

func decodeGroupItem(content []byte, message *GroupItem) error {
	return consumeFields(content, func(number protowire.Number, wireType protowire.Type, field []byte) (int, error) {
		switch number {
		case 1, 2:
			value, length, err := consumeString(field, wireType)
			if number == 1 {
				message.Tag = value
			} else {
				message.Type = value
			}
			return length, err
		case 3, 4:
			value, length, err := consumeVarint(field, wireType)
			if number == 3 {
				message.URLTestTime = int64(value)
			} else {
				message.URLTestDelay = int32(value)
			}
			return length, err
		default:
			return 0, nil
		}
	})
}
