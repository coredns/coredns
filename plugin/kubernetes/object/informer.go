package object

import (
	"reflect"

	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
)

// NewIndexerInformer returns an informer whose cache holds objects converted by convert.
//
// The conversion runs as the informer's transform, when an object enters the
// informer's queue, so neither the queue nor the reflector's WatchList
// temporary store holds the full API objects.
func NewIndexerInformer(lw cache.ListerWatcher, objType runtime.Object, h cache.ResourceEventHandler, indexers cache.Indexers, convert ToFunc) (cache.Indexer, cache.Controller) {
	store, controller := cache.NewInformerWithOptions(cache.InformerOptions{
		ListerWatcher: lw,
		ObjectType:    objType,
		Handler:       h,
		Indexers:      indexers,
		Transform:     transform(objType, convert),
	})
	return store.(cache.Indexer), controller
}

// transform returns a cache.TransformFunc that applies convert to objects of
// objType's type. client-go may pass objects that were already transformed,
// for example when the reflector replaces the queue's contents with its
// WatchList temporary store, so all other objects are returned unchanged.
func transform(objType runtime.Object, convert ToFunc) cache.TransformFunc {
	src := reflect.TypeOf(objType)
	return func(obj any) (any, error) {
		if reflect.TypeOf(obj) != src {
			return obj, nil
		}
		return convert(obj.(meta.Object))
	}
}
