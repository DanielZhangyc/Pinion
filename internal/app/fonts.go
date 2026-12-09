package app

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

const globalFontFamily = "Geist, PingFang SC"

//go:embed fonts/Geist-Regular.ttf
var geistRegularTTF []byte

//go:embed fonts/Geist-Medium.ttf
var geistMediumTTF []byte

//go:embed fonts/Geist-SemiBold.ttf
var geistSemiBoldTTF []byte

//go:embed fonts/Geist-Bold.ttf
var geistBoldTTF []byte

var registerFontsOnce sync.Once

func init() {
	registerFonts()
}

func registerFonts() {
	registerFontsOnce.Do(func() {
		for _, data := range [][]byte{
			geistRegularTTF,
			geistMediumTTF,
			geistSemiBoldTTF,
			geistBoldTTF,
		} {
			if err := ui.RegisterFont(data, "Geist"); err != nil {
				panic("app: register Geist font: " + err.Error())
			}
		}
	})
}
