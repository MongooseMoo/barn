package store

import (
	"maps"

	"github.com/MongooseMoo/barn/types"
)

// WaifProperties reads every override and makes a later write replace the
// whole image, as a structural change such as a property rename does.
func (tx *StoreTxn) WaifProperties(value types.Value) (map[string]types.Value, types.ErrorCode) {
	if tx == nil || tx.store == nil {
		return nil, types.E_INVARG
	}
	image, ec := tx.waifImage(value)
	if ec != types.E_NONE {
		return nil, ec
	}
	image.whole = true
	if image.staged != nil {
		return maps.Clone(image.staged), types.E_NONE
	}
	return image.base.Properties(), types.E_NONE
}
