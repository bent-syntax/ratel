package native

import "testing"

func TestEngine(t *testing.T) {
	_, s, err := Engine("speech")
	if err != nil {
		t.Skip(err)
	}
	var version func() string
	s.Func(&version, "SherpaOnnxGetVersionStr")
	var ort func() string
	s.Func(&ort, "SherpaOnnxGetOnnxruntimeVersionStr")
	if t.Log(version(), ort()); version() != "2.0.4" {
		t.Error(version())
	}
}
