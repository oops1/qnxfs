package main

import "testing"

func TestChipWarnLangs(t *testing.T) {
	for _, l := range []Lang{LangRU, LangEN} {
		SetLang(l)
		if chipWarn(T("st.eccOK")) || chipWarn(T("st.eccNone")) || !chipWarn(Tf("st.eccBad", 3)) {
			t.Error(l.Code())
		}
	}
	SetLang(LangRU)
}
