std = "ngx_lua"
max_line_length = 130

local tests = { std = "+busted", globals = { "ngx", "helpers" }, max_line_length = 160 }
files["dataplane/spec"] = tests
files["plugins/*/spec"] = tests
