package builtins

import (
	"sync"
	"time"
	_ "time/tzdata" // Supply IANA zones on hosts without a zoneinfo database.

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// A host's zoneinfo directory can contain additional names beyond IANA's
// data. Bound the successful entries and never retain invalid names.
const maxCachedTimeZones = 1024

var timeZones struct {
	sync.RWMutex
	locations map[string]*time.Location
}

func loadTimeZone(name string) (*time.Location, error) {
	if name == "" || name == "UTC" || name == "Local" {
		return time.LoadLocation(name)
	}
	timeZones.RLock()
	location := timeZones.locations[name]
	timeZones.RUnlock()
	if location != nil {
		return location, nil
	}

	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	timeZones.Lock()
	defer timeZones.Unlock()
	if cached := timeZones.locations[name]; cached != nil {
		return cached, nil
	}
	if len(timeZones.locations) < maxCachedTimeZones {
		if timeZones.locations == nil {
			timeZones.locations = make(map[string]*time.Location)
		}
		timeZones.locations[name] = location
	}
	return location, nil
}

// builtinTZOffset implements tz_offset(zone [, time]) with the same numeric
// offset format as Mongoose's executables/tz helper.
func builtinTZOffset(_ *Execution, args []types.Value) types.Result {
	location, err := loadTimeZone(args[0].Str())
	if err != nil {
		return types.Err(types.E_INVARG)
	}
	var stamp time.Time
	if len(args) == 2 {
		stamp = time.Unix(args[1].Int(), 0)
	} else {
		stamp = time.Now()
	}
	return types.Ok(types.NewStr(stamp.In(location).Format("-0700")))
}

func tzOffsetDescriptors() []Descriptor {
	return []Descriptor{
		function("tz_offset", Ambient, builtinTZOffset, 1, 2, 2, 0).withCapability(config.BarnExtensions),
	}
}
