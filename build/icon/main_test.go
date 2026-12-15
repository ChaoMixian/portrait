package main

import (
	"image"
	"os"
	"path/filepath"
	"testing"
)

func TestSplitSVGLayersRendersAlpha(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "brand", "icon.svg"))
	if err != nil {
		t.Fatal(err)
	}
	layers, err := splitSVGLayers(data, layerNames...)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range layerNames {
		img, err := renderSVG(layers[name], 128)
		if err != nil {
			t.Fatalf("render %s: %v", name, err)
		}
		if count := alphaPixels(img); count == 0 {
			t.Fatalf("%s layer rendered no pixels", name)
		}
	}
}

func alphaPixels(img image.Image) int {
	count := 0
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0 {
				count++
			}
		}
	}
	return count
}
