package printutil

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"github.com/astronomer/astro-cli/pkg/input"
)

type Suite struct {
	suite.Suite
}

func TestPrintUtil(t *testing.T) {
	suite.Run(t, new(Suite))
}

func (s *Suite) TestTableAddRow() {
	type args struct {
		values []string
		color  bool
	}
	tests := []struct {
		name string
		args args
	}{
		{
			name: "basic case",
			args: args{values: []string{"testing"}, color: false},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tr := &Table{}
			tr.AddRow(tt.args.values, tt.args.color)
			s.Contains(tr.Rows[0].Raw[0], tt.args.values[0])
		})
	}
}

func (s *Suite) TestTablePrint() {
	type fields struct {
		Padding         []int
		RenderedPadding string
		Header          []string
		RenderedHeader  string
		Truncate        bool
		Rows            []Row
		SuccessMsg      string
		NoResultsMsg    string
		ColorRowCode    [2]string
		altPadding      []int
		DynamicPadding  bool
	}
	tests := []*struct {
		name         string
		fields       fields
		wantOut      string
		errAssertion assert.ErrorAssertionFunc
	}{
		{
			name:         "empty table case",
			fields:       fields{NoResultsMsg: "no rows present"},
			wantOut:      "no rows present",
			errAssertion: assert.NoError,
		},
		{
			name:         "basic case",
			fields:       fields{SuccessMsg: "printed all rows", Rows: []Row{{Raw: []string{"testing"}}}},
			wantOut:      "printed all rows",
			errAssertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tr := &Table{
				Padding:         tt.fields.Padding,
				RenderedPadding: tt.fields.RenderedPadding,
				Header:          tt.fields.Header,
				RenderedHeader:  tt.fields.RenderedHeader,
				Truncate:        tt.fields.Truncate,
				Rows:            tt.fields.Rows,
				SuccessMsg:      tt.fields.SuccessMsg,
				NoResultsMsg:    tt.fields.NoResultsMsg,
				ColorRowCode:    tt.fields.ColorRowCode,
				altPadding:      tt.fields.altPadding,
				DynamicPadding:  tt.fields.DynamicPadding,
			}
			out := &bytes.Buffer{}
			if tt.errAssertion(s.T(), tr.Print(out)) {
				return
			}
			s.Contains(out.String(), tt.wantOut)
		})
	}
}

func (s *Suite) TestTablePrintHeader() {
	type fields struct {
		Padding         []int
		RenderedPadding string
		Header          []string
		RenderedHeader  string
		Truncate        bool
		Rows            []Row
		SuccessMsg      string
		NoResultsMsg    string
		ColorRowCode    [2]string
		altPadding      []int
		DynamicPadding  bool
	}
	tests := []*struct {
		name    string
		fields  fields
		wantOut string
	}{
		{
			name:    "basic case",
			fields:  fields{Header: []string{"testing"}},
			wantOut: "testing",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tr := &Table{
				Padding:         tt.fields.Padding,
				RenderedPadding: tt.fields.RenderedPadding,
				Header:          tt.fields.Header,
				RenderedHeader:  tt.fields.RenderedHeader,
				Truncate:        tt.fields.Truncate,
				Rows:            tt.fields.Rows,
				SuccessMsg:      tt.fields.SuccessMsg,
				NoResultsMsg:    tt.fields.NoResultsMsg,
				ColorRowCode:    tt.fields.ColorRowCode,
				altPadding:      tt.fields.altPadding,
				DynamicPadding:  tt.fields.DynamicPadding,
			}
			out := &bytes.Buffer{}
			tr.PrintHeader(out)
			s.Contains(out.String(), tt.wantOut)
		})
	}
}

func (s *Suite) TestTablePrintRows() {
	type fields struct {
		Padding         []int
		RenderedPadding string
		Header          []string
		RenderedHeader  string
		Truncate        bool
		Rows            []Row
		SuccessMsg      string
		NoResultsMsg    string
		ColorRowCode    [2]string
		altPadding      []int
		DynamicPadding  bool
	}
	tests := []*struct {
		name    string
		fields  fields
		wantOut string
	}{
		{
			name:    "basic case",
			fields:  fields{Rows: []Row{{Raw: []string{"testing"}}}},
			wantOut: "testing",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tr := &Table{
				Padding:         tt.fields.Padding,
				RenderedPadding: tt.fields.RenderedPadding,
				Header:          tt.fields.Header,
				RenderedHeader:  tt.fields.RenderedHeader,
				Truncate:        tt.fields.Truncate,
				Rows:            tt.fields.Rows,
				SuccessMsg:      tt.fields.SuccessMsg,
				NoResultsMsg:    tt.fields.NoResultsMsg,
				ColorRowCode:    tt.fields.ColorRowCode,
				altPadding:      tt.fields.altPadding,
				DynamicPadding:  tt.fields.DynamicPadding,
			}
			out := &bytes.Buffer{}
			tr.PrintRows(out)
			s.Contains(out.String(), tt.wantOut)
		})
	}
}

func (s *Suite) TestGetPadding() {
	type args struct {
		padding []int
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "basic case",
			args: args{padding: []int{1, 2}},
			want: " %-1s%-2s",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.Equal(tt.want, getPadding(tt.args.padding))
		})
	}
}

func (s *Suite) TestStrSliceToInterSlice() {
	type args struct {
		ss []string
	}
	tests := []struct {
		name string
		args args
		want []interface{}
	}{
		{
			name: "basic case",
			args: args{ss: []string{"test1", "test2"}},
			want: []interface{}{"test1", "test2"},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.Equal(tt.want, strSliceToInterSlice(tt.args.ss))
		})
	}
}

func (s *Suite) TestTableDynamicPadding() {
	type fields struct {
		altPadding []int
	}
	type args struct {
		row Row
	}
	tests := []struct {
		name           string
		fields         fields
		args           args
		wantAltPadding []int
	}{
		{
			name:           "basic case",
			fields:         fields{altPadding: []int{1}},
			args:           args{row: Row{Raw: []string{"test"}}},
			wantAltPadding: []int{9},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tr := &Table{
				altPadding: tt.fields.altPadding,
			}
			tr.dynamicPadding(tt.args.row)
			s.ElementsMatch(tr.altPadding, tt.wantAltPadding)
		})
	}
}

// A cell from an API reaches the table one line and without escapes, and the
// columns are measured on what is printed.
func (s *Suite) TestTableAddRowCleansCells() {
	tab := Table{Padding: []int{10, 10}, DynamicPadding: true, Header: []string{"NAME", "ID"}}
	tab.AddRow([]string{"prod\x1b]52;c;aGk=\x07\x1b[2J", "a\nb"}, false)
	var buf bytes.Buffer
	s.NoError(tab.Print(&buf))
	s.NotContains(buf.String(), "\x1b")
	s.NotContains(buf.String(), "\x07")
	s.Equal([]string{"prod", "a b"}, tab.Rows[0].Raw)
}

// Printed to anything but a terminal, a table is one tab between cells: no
// padding, no leading space, no color. Its messages go to stderr, so stdout
// is the table alone.
func (s *Suite) TestTablePrintIsPlainWhenNotATerminal() {
	tab := Table{
		DynamicPadding: true,
		Header:         []string{"KEY", "VALUE"},
		NoResultsMsg:   "nothing",
		SuccessMsg:     "done",
		ColorRowCode:   [2]string{"\033[1;32m", "\033[0m"},
	}
	var empty bytes.Buffer
	s.NoError(tab.Print(&empty))
	s.Equal("KEY\tVALUE\n", empty.String(), "the empty message is not on stdout")

	tab.AddRow([]string{"A", "1"}, true)
	tab.AddRow([]string{"LONGER_KEY", ""}, false)
	var buf bytes.Buffer
	s.NoError(tab.Print(&buf))
	s.Equal("KEY\tVALUE\nA\t1\nLONGER_KEY\t\n", buf.String(), "no color, no padding, no success message")
}

func (s *Suite) TestTableMessagesToAPipeAreText() {
	var out, notices bytes.Buffer
	w := input.WithNotices(&out, &notices)

	t := &Table{Header: []string{"NAME"}, SuccessMsg: "x\x1b]52;c;AAAA\x07y\nnext"}
	t.AddRow([]string{"a"}, false)
	s.NoError(t.Print(w))
	s.Equal("NAME\na\n", out.String())
	s.Equal("xy\nnext\n", notices.String())

	out.Reset()
	notices.Reset()
	empty := &Table{Header: []string{"NAME"}, NoResultsMsg: "none\x1b[2J here\x07"}
	s.NoError(empty.Print(w))
	s.Equal("none here\n", notices.String())
}
