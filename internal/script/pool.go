package script

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strconv"
	"sync"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// EncodePool encodes pre-pool-create's packages by name: their places, then the first dump in full and each
// later one as [keys it sets, keys it drops], as Composer minifies metadata. laravel/cloud's 45 MB is 12 MB.
func EncodePool(list []packages.Interface) json.RawMessage {
	fields := dumpAllFields(list)
	var order []string
	places := map[string][]int{}
	for i, pkg := range list {
		name := pkg.Name()
		if _, seen := places[name]; !seen {
			order = append(order, name)
		}
		places[name] = append(places[name], i)
	}

	var out bytes.Buffer
	out.WriteByte('[')
	for g, name := range order {
		if g > 0 {
			out.WriteByte(',')
		}
		out.WriteString("[[")
		for i, place := range places[name] {
			if i > 0 {
				out.WriteByte(',')
			}
			out.WriteString(strconv.Itoa(place))
		}
		out.WriteString("],[")
		var previous []dumpField
		for i, place := range places[name] {
			if i == 0 {
				writeFields(&out, fields[place])
			} else {
				out.WriteByte(',')
				writeChange(&out, previous, fields[place])
			}
			previous = fields[place]
		}
		out.WriteString("]]")
	}
	out.WriteByte(']')
	return out.Bytes()
}

// dumpField is one top-level key of a package dump and its value, both encoded.
type dumpField struct{ key, value string }

// dumpAllFields dumps the packages in parallel. Dumping only reads them.
func dumpAllFields(list []packages.Interface) [][]dumpField {
	fields := make([][]dumpField, len(list))
	workers := min(runtime.GOMAXPROCS(0), len(list)/256+1)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(list); i += workers {
				fields[i] = dumpFields(list[i])
			}
		})
	}
	wg.Wait()
	return fields
}

// dumpFields is a package's dump by key. A dump that cannot be encoded is sent empty, as dumpPackage does.
func dumpFields(pkg packages.Interface) []dumpField {
	dump := packages.Dump(pkg)
	values := dump.Values()
	fields := make([]dumpField, 0, len(values))
	for i, key := range dump.Keys() {
		value, err := phpjson.Encode(values[i], 0)
		if err != nil {
			return nil
		}
		fields = append(fields, dumpField{key: phpjson.MustEncode(key.String(), 0), value: value})
	}
	return fields
}

func writeFields(out *bytes.Buffer, fields []dumpField) {
	out.WriteByte('{')
	for i, field := range fields {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(field.key)
		out.WriteByte(':')
		out.WriteString(field.value)
	}
	out.WriteByte('}')
}

// writeChange writes a version as the keys whose values differ from the previous version's, and the keys
// the previous version has and this one doesn't.
func writeChange(out *bytes.Buffer, previous, current []dumpField) {
	before := make(map[string]string, len(previous))
	for _, field := range previous {
		before[field.key] = field.value
	}
	var set []dumpField
	for _, field := range current {
		if value, ok := before[field.key]; !ok || value != field.value {
			set = append(set, field)
		}
		delete(before, field.key)
	}
	out.WriteByte('[')
	writeFields(out, set)
	out.WriteString(",[")
	first := true
	for _, field := range previous {
		if _, dropped := before[field.key]; !dropped {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.WriteString(field.key)
	}
	out.WriteString("]]")
}
