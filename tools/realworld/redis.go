package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const redisPort = "17379"

var redis = &program{
	name: "redis", repo: "redis/redis", tag: "8.12.2", commit: "048c952b2e2625af56ed152431a18556804a322d",
	build:    `make -C src -j$JOBS CC="$CC" OPTIMIZATION=-O0 redis-server redis-cli`,
	recorded: true,
	exe:      "src/redis-server",
	args: func(r *run) []string {
		return []string{"--port", redisPort, "--save", "", "--appendonly", "no", "--dir", r.dir}
	},
	setup: func(r *run) error {
		if !poll(10*time.Second, func() bool { got, _ := r.redis("PING"); return got == "PONG" }) {
			return fmt.Errorf("it doesn't answer")
		}
		_, err := r.redis("SET kept here")
		return err
	},
	probe: (*run).redis,
	state: func(r *run) error {
		got, err := r.redis("GET kept")
		if err == nil && got != "here" {
			err = fmt.Errorf("the key has %q", got)
		}
		return err
	},
	edits: []edit{
		{
			name: "ECHO answers with a prefix", kind: body,
			file:  "src/server.c",
			old:   "void echoCommand(client *c) {\n    addReplyBulk(c,c->argv[1]);",
			new:   "void echoCommand(client *c) {\n    addReplyBulkSds(c,sdscatprintf(sdsempty(),\"you said %s\",(char*)c->argv[1]->ptr));",
			probe: "ECHO hi", was: "hi", want: `^you said hi$`,
		},
		{
			name: "the name of an encoding", kind: switches,
			file:  "src/object.c",
			old:   `case OBJ_ENCODING_EMBSTR: return "embstr";`,
			new:   `case OBJ_ENCODING_EMBSTR: return "embedded-string";`,
			probe: "SET e abc; OBJECT ENCODING e", was: "embstr", want: `embedded-string$`,
		},
		{
			name: "GEODIST knows yards", kind: body,
			file:  "src/geo.c",
			old:   "        return 1609.34;\n    } else {",
			new:   "        return 1609.34;\n    } else if (!strcasecmp(u, \"yd\")) {\n        return 0.9144;\n    } else {",
			probe: "GEOADD g 13.361389 38.115556 a 15.087269 37.669026 b; GEODIST g a b yd", was: "unsupported unit", want: `^\d\n174\d{3}`,
		},
		{
			name: "an error message", kind: text,
			file:  "src/t_string.c",
			old:   `"string exceeds maximum allowed size (proto-max-bulk-len)"`,
			new:   `"this string is too long, see proto-max-bulk-len"`,
			probe: "SETRANGE long 600000000 x", was: "exceeds maximum", want: `this string is too long`,
		},
		{
			name: "the help of a command", kind: text,
			file:  "src/slowlog.c",
			old:   `"    Return the length of the slowlog.",`,
			new:   `"    Say how many entries the slowlog has.",`,
			probe: "SLOWLOG HELP", was: "Return the length", want: `Say how many entries`,
		},
		{
			name: "the version, in a header that every file includes", kind: macro,
			file:  "src/version.h",
			old:   `"8.12.2"`,
			new:   `"8.12.2-live"`,
			probe: "INFO server", was: "redis_version:8.12.2", want: `redis_version:8\.12\.2-live`,
		},
		{
			name: "a static function called by qsort", kind: static,
			file:  "src/geo.c",
			old:   "    return -sort_gp_asc(a, b);",
			new:   "    return sort_gp_asc(a, b);",
			probe: "GEOADD g 13.361389 38.115556 a 15.087269 37.669026 b; GEOSEARCH g FROMLONLAT 15 37 BYRADIUS 300 km DESC", was: "a\nb", want: `b\na$`,
		},
		{
			name: "a table of bit counts", kind: table,
			file:  "src/bitops.c",
			old:   "    B6(0), B6(1), B6(1), B6(2)\n    #undef B6",
			new:   "    B6(5), B6(1), B6(1), B6(2)\n    #undef B6",
			probe: "SET bits a; SETRANGE bits 0 !; BITCOUNT bits", was: "OK\n1\n2", want: `^OK\n1\n7$`,
		},
		{
			name: "PING shouts back, through a new function", kind: added,
			file:  "src/server.c",
			old:   "        else\n            addReplyBulk(c,c->argv[1]);\n    }\n}\n\nvoid echoCommand",
			new:   "        else\n            replyLoud(c,c->argv[1]->ptr);\n    }\n}\n\nvoid echoCommand",
			also:  []change{{"src/server.c", "void pingCommand(client *c) {", "static void replyLoud(client *c, const char *text) {\n    sds s = sdsnew(text);\n    sdstoupper(s);\n    addReplyBulkSds(c,s);\n}\n\nvoid pingCommand(client *c) {"}},
			probe: "PING hello", was: "hello", want: `^HELLO$`,
		},
		{
			name: "TIME counts its calls", kind: variable,
			file:  "src/server.c",
			old:   "void timeCommand(client *c) {\n    addReplyArrayLen(c,2);",
			new:   "void timeCommand(client *c) {\n    static long long calls;\n    addReplyArrayLen(c,3);\n    addReplyBulkSds(c,sdscatprintf(sdsempty(),\"%lld calls\",++calls));",
			probe: "TIME", want: `^\d+ calls\n`,
		},
		{
			name: "the counter's text; the count goes on", kind: text,
			file:  "src/server.c",
			old:   `"%lld calls"`,
			new:   `"%lld questions"`,
			probe: "TIME", want: `^([2-9]|\d\d+) questions\n`,
		},
		{
			name: "a field in the client struct", kind: layout,
			file:  "src/server.h",
			old:   "    uint64_t flags;         /* Client flags: CLIENT_* macros. */\n",
			new:   "    uint64_t flags;         /* Client flags: CLIENT_* macros. */\n    uint64_t echoes;\n",
			also:  []change{{"src/server.c", `"you said %s",(char*)c->argv[1]->ptr`, `"echo %d of %s",(int)++c->echoes,(char*)c->argv[1]->ptr`}},
			probe: "ECHO hi", want: `^echo 1 of hi$`,
		},
		{
			name: "a table that isn't const", kind: initial,
			file:  "src/db.c",
			old:   "char *obj_type_name[OBJ_TYPE_MAX] = {\n    \"string\",",
			new:   "char *obj_type_name[OBJ_TYPE_MAX] = {\n    \"text\",",
			probe: "TYPE kept", was: "string", want: `^text$`,
		},
		{
			name: "the timer writes to the log", kind: body,
			file:  "src/server.c",
			old:   "    server.hz = server.config_hz;\n    /* Adapt",
			new:   "    server.hz = server.config_hz;\n    if (server.cronloops % 4 == 0) serverLog(LL_WARNING,\"cron loop %d\",server.cronloops);\n    /* Adapt",
			probe: "output", want: `cron loop \d+`,
		},
		{
			name: "INCR counts in tens", kind: body,
			file:  "src/t_string.c",
			old:   "    value += incr;\n\n    if (o && o->refcount == 1",
			new:   "    value += incr * 10;\n\n    if (o && o->refcount == 1",
			probe: "SET n 1; INCR n", was: "OK\n2", want: `^OK\n11$`,
		},
		{
			name: "a new function in another file", kind: added,
			file: "src/util.h",
			old:  "int string2ll(const char *s, size_t slen, long long *value);\n",
			new:  "int string2ll(const char *s, size_t slen, long long *value);\nlong long roundUp(long long n, long long step);\n",
			also: []change{
				{"src/util.c", "int ll2string(char *dst, size_t dstlen, long long svalue) {", "long long roundUp(long long n, long long step) {\n    return (n + step - 1) / step * step;\n}\n\nint ll2string(char *dst, size_t dstlen, long long svalue) {"},
				{"src/t_string.c", "    addReplyLongLong(c,stringObjectLen(kv));\n", "    addReplyLongLong(c,roundUp(stringObjectLen(kv),8));\n"},
			},
			probe: "SET s abcde; STRLEN s", was: "OK\n5", want: `^OK\n8$`,
		},
		{
			name: "a function in a const table of pointers", kind: static,
			file:  "src/t_set.c",
			old:   "static unsigned long isSize(const robj *set) {\n    return",
			new:   "static unsigned long isSize(const robj *set) {\n    return 1000 +",
			probe: "DEL u; SADD u 1 2 3; SCARD u", was: "\n3\n3", want: `\n1003$`,
		},
		{
			name: "a function that Lua calls", kind: static,
			file:  "src/script_lua.c",
			old:   "    sha1hex(digest,s,len);\n    lua_pushstring(lua,digest);",
			new:   "    sha1hex(digest,s,len);\n    digest[0] = '#';\n    lua_pushstring(lua,digest);",
			probe: "EVAL return(redis.sha1hex('')) 0", was: "da39a3ee", want: `^#a39a3ee`,
		},
		{
			name: "the text of LOLWUT", kind: text,
			file:  "src/lolwut.c",
			old:   "    sds rendered = sdsnew(\"Redis ver. \");",
			new:   "    sds rendered = sdsnew(\"Redis, edited while it runs. \");",
			probe: "LOLWUT VERSION 99", was: "Redis ver.", want: `edited while it runs`,
		},
		{
			name: "the loop of a background thread", kind: loop,
			file:  "src/bio.c",
			old:   "        /* The loop always starts with the lock hold. */\n",
			new:   "        /* The loop always starts with the lock hold. */\n        serverLog(LL_WARNING,\"background worker %lu is ready\",worker);\n",
			probe: "CONFIG SET lazyfree-lazy-user-flush yes; FLUSHDB ASYNC; SET kept here; background", want: `background worker \d is ready`,
		},
	},
}

func (r *run) redis(commands string) (string, error) {
	var out []string
	for _, c := range strings.Split(commands, "; ") {
		if c == "background" {
			out = append(out, r.out.from(0))
			continue
		}
		got, err := r.ask(filepath.Join(r.dir, "src/redis-cli"), append([]string{"-p", redisPort}, strings.Fields(c)...)...)
		if err != nil {
			return "", err
		}
		out = append(out, got)
	}
	return strings.Join(out, "\n"), nil
}
