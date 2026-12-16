//go:build darwin

package desktop

// CoreGraphics values used through Objective-C messages. The layouts match
// CGPoint, CGSize and CGRect on 64-bit macOS.
type cgPoint struct{ X, Y float64 }

type cgSize struct{ Width, Height float64 }

type cgRect struct {
	Origin cgPoint
	Size   cgSize
}
