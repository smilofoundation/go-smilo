package backend

import (
	"reflect"
	"sync"
	"unsafe"

	"github.com/golang/mock/gomock"
)

// controllerSatisfied tells whether every expected call of the controller was made. The vendored gomock (v1.3.1) has
// no Satisfied (go.uber.org/mock, which upstream uses, has): the check of Finish is repeated on the same fields
// without ending the controller.
func controllerSatisfied(ctrl *gomock.Controller) bool {
	v := reflect.ValueOf(ctrl).Elem()
	mu := reflect.NewAt(v.FieldByName("mu").Type(), unsafe.Pointer(v.FieldByName("mu").UnsafeAddr())).Interface().(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	calls := v.FieldByName("expectedCalls")
	calls = reflect.NewAt(calls.Type(), unsafe.Pointer(calls.UnsafeAddr())).Elem()
	failures := calls.MethodByName("Failures").Call(nil)[0]
	return failures.Len() == 0
}

type condMatcher func(x interface{}) bool

func (c condMatcher) Matches(x interface{}) bool { return c(x) }
func (c condMatcher) String() string             { return "satisfies the condition" }

// gomockCond is gomock.Cond of go.uber.org/mock, which the vendored gomock (v1.3.1) does not have.
func gomockCond(f func(x interface{}) bool) gomock.Matcher { return condMatcher(f) }
