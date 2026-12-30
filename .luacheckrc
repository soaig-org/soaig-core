std = "ngx_lua"
max_line_length = 130
max_cyclomatic_complexity = 10

local tests = { std = "+busted", globals = { "ngx", "helpers" }, max_line_length = 160 }
files["dataplane/spec"] = tests
files["plugins/*/spec"] = tests
files["marketplace/plugins/*/spec"] = tests
files["tests/load.lua"] = { globals = { "wrk", "request", "done" } }
