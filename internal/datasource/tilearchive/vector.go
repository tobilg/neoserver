package tilearchive

import "google.golang.org/protobuf/encoding/protowire"

// Count geometry directly in the immutable protobuf. Avoid building a second,
// expanded object graph (or trusting a claimed command count for allocation).
func validateVector(data []byte, l limits, declared map[string]bool) error {
	layers := 0
	err := fields(data, 3, func(layer []byte) error {
		named := false
		err := fields(layer, 1, func(name []byte) error {
			if named || !declared[string(name)] {
				return ErrInvalid
			}
			named = true
			return nil
		})
		if err != nil || !named {
			return ErrInvalid
		}
		layers++
		return fields(layer, 2, func(feature []byte) error {
			l.features--
			if l.features < 0 {
				return ErrLimit
			}
			return fields(feature, 4, func(geom []byte) error {
				for len(geom) > 0 {
					cmd, n := protowire.ConsumeVarint(geom)
					if n < 0 || cmd > 1<<32-1 || cmd < 8 {
						return ErrInvalid
					}
					geom = geom[n:]
					count := int(cmd >> 3)
					switch cmd & 7 {
					case 7:
						if count != 1 {
							return ErrInvalid
						}
						continue
					case 1, 2:
					default:
						return ErrInvalid
					}
					l.vertices -= count
					if l.vertices < 0 {
						return ErrLimit
					}
					for range count * 2 {
						_, n = protowire.ConsumeVarint(geom)
						if n < 0 {
							return ErrInvalid
						}
						geom = geom[n:]
					}
				}
				return nil
			})
		})
	})
	if err == nil && layers == 0 && len(data) > 0 {
		return ErrInvalid
	}
	return err
}

func fields(data []byte, want protowire.Number, visit func([]byte) error) error {
	for len(data) > 0 {
		id, typ, n := protowire.ConsumeTag(data)
		if n < 0 || typ == protowire.StartGroupType || typ == protowire.EndGroupType {
			return ErrInvalid
		}
		data = data[n:]
		if id == want {
			if typ != protowire.BytesType {
				return ErrInvalid
			}
			b, size := protowire.ConsumeBytes(data)
			if size < 0 {
				return ErrInvalid
			}
			if err := visit(b); err != nil {
				return err
			}
			n = size
		} else {
			n = protowire.ConsumeFieldValue(id, typ, data)
			if n < 0 {
				return ErrInvalid
			}
		}
		data = data[n:]
	}
	return nil
}
