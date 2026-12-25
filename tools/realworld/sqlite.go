package main

import (
	"fmt"
	"strings"
)

// SQLite is mostly shipped as one large generated file. Its developers edit
// the separate ones, so those are built.
var sqlite = &program{
	name: "sqlite", repo: "sqlite/sqlite", tag: "version-3.55.0", commit: "65ceee7c97b1ec3db2c2e76a78f3c254abc1d473",
	build: `[ -f Makefile ] || CC="$CC" CFLAGS="-g -O0" ./configure --debug --disable-amalgamation --disable-tcl --disable-shared
make -j$JOBS CC="$CC" shell.c libsqlite3.a
[ shell.o -nt shell.c ] || $CC -g -O0 -DSQLITE_DEBUG -I. -c shell.c -o shell.o
$CC -g -o sqlite3 shell.o libsqlite3.a -lm -lz -lpthread -ldl`,
	recorded: true,
	exe:      "sqlite3",
	args:     func(r *run) []string { return []string{"-batch", ":memory:"} },
	setup: func(r *run) error {
		_, err := r.sql("CREATE TABLE kept(x); INSERT INTO kept VALUES('here')")
		return err
	},
	probe: (*run).sql,
	state: func(r *run) error {
		got, err := r.sql("SELECT x FROM kept")
		if err == nil && got != "here" {
			err = fmt.Errorf("the table has %q", got)
		}
		return err
	},
	edits: []edit{
		{
			name: "upper() writes E as 3", kind: static,
			file:  "src/func.c",
			old:   "        z1[i] = (char)sqlite3Toupper(z2[i]);",
			new:   "        z1[i] = z2[i]=='e' ? '3' : (char)sqlite3Toupper(z2[i]);",
			probe: "SELECT upper('hello')", was: "HELLO", want: `^H3LLO$`,
		},
		{
			name: "length() of a number", kind: switches,
			file:  "src/func.c",
			old:   "    case SQLITE_FLOAT: {\n      sqlite3_result_int(context, sqlite3_value_bytes(argv[0]));",
			new:   "    case SQLITE_FLOAT: {\n      sqlite3_result_int(context, 2*sqlite3_value_bytes(argv[0]));",
			probe: "SELECT length(12345)", was: "5", want: `^10$`,
		},
		{
			name: "a table of digits", kind: table,
			file:  "src/func.c",
			old:   "  '8', '9', 'A', 'B', 'C', 'D', 'E', 'F'\n};\n\n",
			new:   "  '8', '9', 'a', 'b', 'c', 'd', 'e', 'f'\n};\n\n",
			probe: "SELECT hex('zz')", was: "7A7A", want: `^7a7a$`,
		},
		{
			name: "an error message", kind: text,
			file:  "src/build.c",
			old:   `"no such view" : "no such table"`,
			new:   `"no such view" : "there is no table"`,
			probe: "SELECT * FROM missing", was: "no such table", want: `there is no table: missing`,
		},
		{
			name: "an error message in a callback", kind: text,
			file:  "src/resolve.c",
			old:   `"no such function: %#T"`,
			new:   `"what is %#T?"`,
			probe: "SELECT missing(1)", was: "no such function", want: `what is missing\?`,
		},
		{
			name: "the multiplication of the virtual machine", kind: switches,
			file:  "src/vdbe.c",
			old:   "      case OP_Multiply:    rB *= rA;       break;",
			new:   "      case OP_Multiply:    rB = rB*rA + 0.5; break;",
			probe: "SELECT 2.0*4.0", was: "8.0", want: `^8\.5$`,
		},
		{
			name: "strftime() knows the half of the year", kind: switches,
			file:  "src/date.c",
			old:   "      case 'j': {  /* Day of year.  Jan01==1, Jan02==2, and so forth */\n",
			new:   "      case 'h': {\n        sqlite3_str_appendf(pRes,\"H%d\",x.M>6 ? 2 : 1);\n        break;\n      }\n      case 'j': {  /* Day of year.  Jan01==1, Jan02==2, and so forth */\n",
			probe: "SELECT coalesce(strftime('%h','2024-08-01'),'none')", was: "none", want: `^H2$`,
		},
		{
			name: "a macro in the main header", kind: macro,
			file:  "src/sqliteInt.h",
			old:   "# define sqlite3Toupper(x)  ((x)&~(sqlite3CtypeMap[(unsigned char)(x)]&0x20))",
			new:   "# define sqlite3Toupper(x)  ((x)=='z' ? 'z' : ((x)&~(sqlite3CtypeMap[(unsigned char)(x)]&0x20)))",
			probe: "SELECT upper('puzzle')", was: "PUZZL3", want: `^PUzzL3$`,
		},
		{
			name: "sign() through a new function", kind: added,
			file:  "src/func.c",
			old:   "  sqlite3_result_int(context, x<0.0 ? -1 : x>0.0 ? +1 : 0);",
			new:   "  sqlite3_result_text(context, signName(x), -1, SQLITE_STATIC);",
			also:  []change{{"src/func.c", "static void signFunc(\n", "static const char *signName(double x){\n  if( x<0.0 ) return \"minus\";\n  return x>0.0 ? \"plus\" : \"zero\";\n}\nstatic void signFunc(\n"}},
			probe: "SELECT sign(-5)", was: "-1", want: `^minus$`,
		},
		{
			name: "random() counts, for tests", kind: variable,
			file:  "src/func.c",
			old:   "    r = -(r & LARGEST_INT64);\n  }\n  sqlite3_result_int64(context, r);",
			new:   "    r = -(r & LARGEST_INT64);\n  }\n  static i64 nCall;\n  r = ++nCall*1000;\n  sqlite3_result_int64(context, r);",
			probe: "SELECT random()", want: `^\d{1,2}000$`,
		},
		{
			name: "the counting goes on", kind: static,
			file:  "src/func.c",
			old:   "  r = ++nCall*1000;",
			new:   "  r = ++nCall*1000+7;",
			probe: "SELECT random()", want: `^([2-9]|\d\d)007$`,
		},
		{
			name: "a field in the value struct", kind: layout,
			file:  "src/vdbeInt.h",
			old:   "  int n;              /* Number of characters in string value, excluding '\\0' */\n",
			new:   "  int n;              /* Number of characters in string value, excluding '\\0' */\n  int nUse;\n",
			also:  []change{{"src/func.c", "2*sqlite3_value_bytes(argv[0])", "3*sqlite3_value_bytes(argv[0])"}},
			probe: "SELECT length(12345)", was: "10", want: `^15$`,
		},
		{
			name: "a new SQL function, registered at the start", kind: startup,
			file:  "src/func.c",
			old:   "    FUNCTION(upper,              1, 0, 0, upperFunc        ),\n",
			new:   "    FUNCTION(upper,              1, 0, 0, upperFunc        ),\n    FUNCTION(shout,              1, 0, 0, upperFunc        ),\n",
			probe: "SELECT shout('hello')", was: "what is shout?", want: `^H3LLO$`,
		},
		{
			name: "a collation, called through a pointer", kind: static,
			file:  "src/main.c",
			old:   "  if( 0==r ){\n    r = nKey1-nKey2;\n  }\n  return r;\n}\n\n/*\n** Return the ROWID",
			new:   "  if( 0==r ){\n    r = nKey1-nKey2;\n  }\n  return -r;\n}\n\n/*\n** Return the ROWID",
			probe: "SELECT group_concat(c) FROM (SELECT column1 AS c FROM (VALUES('B'),('a'),('c')) ORDER BY c COLLATE NOCASE)", was: "a,B,c", want: `^c,B,a$`,
		},
		{
			name: "the text of a query plan", kind: text,
			file:  "src/wherecode.c",
			old:   `isSearch ? "SEARCH" : "SCAN",`,
			new:   `isSearch ? "SEARCH" : "READ ALL OF",`,
			probe: "EXPLAIN QUERY PLAN SELECT x FROM kept", was: "SCAN kept", want: `READ ALL OF kept`,
		},
		{
			name: "total() rounds up", kind: static,
			file: "src/func.c",
			old:  "      r = (double)(p->iSum);\n    }\n  }\n  sqlite3_result_double(context, r);",
			new:  "      r = (double)(p->iSum);\n    }\n  }\n  sqlite3_result_double(context, sqlite3RoundTo(r, 10));",
			also: []change{
				{"src/sqliteInt.h", "int sqlite3AddInt64(i64*,i64);", "int sqlite3AddInt64(i64*,i64);\ndouble sqlite3RoundTo(double,int);"},
				{"src/util.c", "int sqlite3AddInt64(i64 *pA, i64 iB){", "double sqlite3RoundTo(double r, int nStep){\n  i64 n = (i64)r;\n  return (double)((n + nStep - 1)/nStep*nStep);\n}\nint sqlite3AddInt64(i64 *pA, i64 iB){"},
			},
			probe: "SELECT total(column1) FROM (VALUES(1),(2))", was: "3.0", want: `^10\.0$`,
		},
		{
			name: "the table behind printf()", kind: table,
			file:  "src/printf.c",
			old:   "  /* 16 */  {  'X', 16, 8, etRADIX,      0,  4,  0 },",
			new:   "  /* 16 */  {  'X', 16, 8, etRADIX,     16,  4,  0 },",
			probe: "SELECT printf('%X',255)", was: "FF", want: `^ff$`,
		},
		{
			name: "a const table that other files read", kind: table,
			file:  "src/global.c",
			old:   "  SQLITE_AFF_BLOB,\n  SQLITE_AFF_INTEGER,\n  SQLITE_AFF_INTEGER,\n",
			new:   "  SQLITE_AFF_BLOB,\n  SQLITE_AFF_TEXT,\n  SQLITE_AFF_INTEGER,\n",
			probe: "DROP TABLE IF EXISTS q; CREATE TABLE q(x INT); INSERT INTO q VALUES(12); SELECT typeof(x) FROM q", was: "integer", want: `^text$`,
		},
		{
			name: "a table that isn't const", kind: initial,
			file:  "src/global.c",
			old:   "  \"INTEGER\",\n  \"REAL\",\n  \"TEXT\"\n};",
			new:   "  \"INTEGER\",\n  \"DOUBLE\",\n  \"TEXT\"\n};",
			probe: "DROP TABLE IF EXISTS r; CREATE TABLE r(x REAL); PRAGMA table_info(r)", was: "REAL", want: `DOUBLE`,
		},
		{
			name: "the loop that reads the input", kind: loop,
			file:  "shell.c",
			old:   "      /* Just swallow single-line whitespace */\n",
			new:   "      /* Just swallow single-line whitespace */\n      cli_puts(\"(an empty line)\\n\", p->out);\n",
			probe: "\nSELECT 1", was: "1", want: `^\(an empty line\)`,
		},
	},
}

func (r *run) sql(query string) (string, error) {
	got, err := r.talk(query+";\n.print @@@\n", "@@@\n")
	return strings.TrimSpace(got), err
}
