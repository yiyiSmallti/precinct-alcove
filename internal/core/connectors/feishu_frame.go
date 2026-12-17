package connectors

import (
	"bytes"
	"encoding/binary"
	"strconv"
)

// Feishu pbbp2 uses protobuf varints for SeqID, LogID, service and method,
// and length-delimited fields for repeated key/value headers and payload.
// Preserve the complete envelope (including 64-bit IDs) for the event ACK.
func pbBytes(dst []byte, field byte, value []byte) []byte {
	dst = binary.AppendUvarint(append(dst, field<<3|2), uint64(len(value)))
	return append(dst, value...)
}
func pbHeader(dst []byte, name, value string) []byte {
	return pbBytes(dst, 5, pbBytes(pbBytes(nil, 1, []byte(name)), 2, []byte(value)))
}
func feishuPing(service uint64) []byte {
	b := binary.AppendUvarint([]byte{8, 0, 16, 0, 24}, service)
	return pbHeader(append(b, 32, 0), "type", "ping")
}
func pbFields(b []byte, visit func(uint64, uint64, []byte, []byte) error) error {
	for len(b) > 0 {
		orig := b
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag < 8 {
			return errProtocol
		}
		b = b[n:]
		var val uint64
		var data []byte
		switch tag & 7 {
		case 0, 2:
			val, n = binary.Uvarint(b)
			if n <= 0 {
				return errProtocol
			}
			b = b[n:]
			if tag&7 == 2 {
				if val > uint64(len(b)) {
					return errProtocol
				}
				data = b[:val]
				b = b[val:]
			}
		case 1, 5:
			size := 4
			if tag&7 == 1 {
				size = 8
			}
			if len(b) < size {
				return errProtocol
			}
			b = b[size:]
		default:
			return errProtocol
		}
		if err := visit(tag, val, data, orig[:len(orig)-len(b)]); err != nil {
			return err
		}
	}
	return nil
}

type fragments map[string][][]byte

func (f fragments) decode(b []byte) (payload, ack []byte, err error) {
	h := map[string]string{}
	var method uint64
	var envelope []byte
	err = pbFields(b, func(tag, n uint64, v, raw []byte) error {
		if tag == 66 {
			payload = v
			return nil
		}
		envelope = append(envelope, raw...)
		if tag == 32 {
			method = n
		}
		if tag == 42 {
			var k, value string
			if e := pbFields(v, func(t, _ uint64, d, _ []byte) error {
				switch t {
				case 10:
					k = string(d)
				case 18:
					value = string(d)
				}
				return nil
			}); e != nil {
				return e
			}
			h[k] = value
		}
		return nil
	})
	if err != nil || method != 1 || h["type"] != "event" {
		return nil, nil, err
	}
	id := h["message_id"]
	sum, e1 := strconv.Atoi(h["sum"])
	seq, e2 := strconv.Atoi(h["seq"])
	if id == "" || e1 != nil || e2 != nil || sum < 1 || sum > 1024 || seq < 0 || seq >= sum {
		return nil, nil, errProtocol
	}
	if sum > 1 {
		if f[id] == nil {
			if len(f) >= 16 {
				return nil, nil, errProtocol
			}
			f[id] = make([][]byte, sum)
		}
		if len(f[id]) != sum {
			return nil, nil, errProtocol
		}
		f[id][seq] = bytes.Clone(payload)
		size, complete := 0, true
		for _, v := range f[id] {
			size += len(v)
			complete = complete && v != nil
		}
		if size > 4<<20 {
			return nil, nil, errProtocol
		}
		if !complete {
			return nil, nil, nil
		}
		payload = bytes.Join(f[id], nil)
		delete(f, id)
	}
	return payload, pbBytes(pbHeader(envelope, "biz_rt", "0"), 8, []byte(`{"code":200}`)), nil
}
