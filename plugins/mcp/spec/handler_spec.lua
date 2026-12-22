local cjson = require "cjson.safe"
local mcp = require "plugins.mcp.handler"
local router = require "soaig.router"

local MODERN = "2026-07-28"
local META = "io.modelcontextprotocol/"

describe("mcp", function()
  after_each(helpers.reset)

  local GET_ORDER = {
    name = "get_order", enabled = true, description = "Reads an order.", method = "GET", path = "/{id}", query = {}, headers = {},
    input_schema = { type = "object", properties = { id = { type = "string" } }, required = setmetatable({ "id" }, cjson.array_mt) },
  }
  local CREATE_ORDER = {
    name = "create_order", enabled = true, description = "Creates an order.", method = "POST", path = "/", query = {},
    headers = { reference = "X-Reference" }, body = "body", input_schema = { type = "object" },
  }
  local HIDDEN = {
    name = "delete_order", enabled = false, description = "Deletes an order.", method = "DELETE", path = "/{id}", query = {},
    headers = {}, input_schema = { type = "object" },
  }

  -- The defaults are those of schema.json, which the control plane fills in.
  local function prepare(options)
    options = options or {}
    return mcp.prepare({
      path = "/mcp", base_path = "/", instructions = "Be kind.", allowed_origins = options.allowed_origins or {},
      max_response_size = options.max_response_size or 1024, tools = options.tools or { GET_ORDER, CREATE_ORDER, HIDDEN, GET_ORDER },
    })
  end

  --- Sends a body to the endpoint, on a route with the prefix /orders.
  local function post(body, options)
    options = options or {}
    options.method, options.body, options.path = options.method or "POST", body, options.path or "/orders/mcp"
    options.headers = options.headers or {}
    options.headers["Content-Length"] = #body
    options.var = { http_content_length = options.size or #body }
    options.max_body_size = 10 ^ 7
    local request = helpers.context(options)
    local ctx = request.ctx.soaig
    ctx.route.strip_path, ctx.route.paths, ctx.route.methods, ctx.prefix_length = true, { "/orders" }, options.methods, 7
    ctx.snapshot.router = router.new({ ctx.route })
    mcp.access(options.conf or prepare())
    return request
  end

  local function answer(request)
    return cjson.decode(request.body())
  end

  --- A request before 2026-07-28.
  local function legacy(method, params, options)
    return post(cjson.encode({ jsonrpc = "2.0", id = 1, method = method, params = params }), options)
  end

  --- A request that describes itself. `headers` replaces some of its headers.
  local function modern(method, params, headers, meta)
    params = params or {}
    params._meta = meta or { [META .. "protocolVersion"] = MODERN, [META .. "clientCapabilities"] = {} }
    local all = { ["MCP-Protocol-Version"] = MODERN, ["Mcp-Method"] = method, ["Mcp-Name"] = params.name }
    for name, value in pairs(headers or {}) do
      all[name] = value or nil
    end
    return post(cjson.encode({ jsonrpc = "2.0", id = "a", method = method, params = params }), { headers = all })
  end

  --- Plays the answer of the service, in chunks.
  local function respond(request, conf, status, headers, chunks)
    request.status = status
    request.resp.get_headers = function() return headers end
    mcp.header_filter()
    local sent = {}
    for i, chunk in ipairs(chunks) do
      request.arg = { chunk, i == #chunks }
      mcp.body_filter(conf)
      sent[#sent + 1] = request.arg[1]
    end
    return cjson.decode(table.concat(sent)).result
  end

  describe("endpoint", function()
    it("leaves the other paths of the route to the API", function()
      local request = post("{}", { path = "/orders/42" })
      assert.is_nil(request.exited)
      mcp.header_filter()
      mcp.body_filter(prepare())
      mcp.log()
      assert.same({}, request.header)
    end)

    it("only accepts POST", function()
      local request = post("", { method = "GET" })
      assert.equal(405, request.exited)
      assert.equal("POST", request.header.Allow)
    end)

    it("refuses the pages of other websites", function()
      assert.equal(403, legacy("ping", nil, { headers = { Origin = "https://evil.example" } }).exited)
      local conf = prepare({ allowed_origins = { "https://App.example" } })
      assert.equal(200, legacy("ping", nil, { conf = conf, headers = { Origin = "https://app.example" } }).exited)
    end)

    it("refuses what is not one JSON-RPC request", function()
      for body, code in pairs({
        ["{"] = -32700, [""] = -32700, ["[]"] = -32600, ["1"] = -32600, ['{"method":"ping"}'] = -32600, ['{"jsonrpc":"2.0"}'] = -32600,
        ['{"jsonrpc":"2.0","method":"ping","id":null}'] = -32600, ['{"jsonrpc":"2.0","method":"ping","id":1,"params":[]}'] = -32602,
      }) do
        local request = post(body)
        assert.equal(400, request.exited)
        assert.equal(code, answer(request).error.code)
      end
    end)

    it("refuses a message that is too large", function()
      assert.equal(413, post("{}", { size = 2000000 }).exited)
    end)

    it("accepts notifications without answering", function()
      local request = post('{"jsonrpc":"2.0","method":"notifications/initialized"}')
      assert.equal(202, request.exited)
      assert.equal("", request.body())
    end)
  end)

  describe("before 2026-07-28", function()
    it("agrees on a version", function()
      for requested, agreed in pairs({ ["2025-06-18"] = "2025-06-18", ["2025-11-25"] = "2025-11-25", ["2024-11-05"] = "2025-11-25" }) do
        local result = answer(legacy("initialize", { protocolVersion = requested })).result
        assert.equal(agreed, result.protocolVersion)
        assert.equal("orders", result.serverInfo.name)
        assert.equal("Be kind.", result.instructions)
      end
    end)

    it("answers ping, and names an unknown method", function()
      assert.equal(1, answer(legacy("ping", nil, { headers = { ["MCP-Protocol-Version"] = "2025-11-25" } })).id)
      local request = legacy("resources/list")
      assert.equal(200, request.exited)
      assert.equal(-32601, answer(request).error.code)
    end)
  end)

  describe("since 2026-07-28", function()
    it("describes the server", function()
      local result = answer(modern("server/discover")).result
      assert.same({ MODERN, "2025-11-25", "2025-06-18" }, result.supportedVersions)
      assert.equal("complete", result.resultType)
      assert.equal("private", result.cacheScope)
      assert.equal("orders", result._meta[META .. "serverInfo"].name)
    end)

    it("answers 404 to an unknown method", function()
      local request = modern("resources/list")
      assert.equal(404, request.exited)
      assert.equal(-32601, answer(request).error.code)
    end)

    it("refuses headers that differ from the body", function()
      for name, value in pairs({ ["Mcp-Method"] = "tools/list", ["Mcp-Name"] = "other", ["MCP-Protocol-Version"] = false }) do
        local headers = { [name] = value }
        local request = modern("tools/call", { name = "get_order", arguments = { id = "42" } }, headers)
        assert.equal(400, request.exited)
        assert.equal(-32020, answer(request).error.code)
      end
    end)

    it("reads the headers that are encoded", function()
      local name = "=?base64?" .. ngx.encode_base64("get_order") .. "?="
      assert.is_nil(modern("tools/call", { name = "get_order", arguments = { id = "42" } }, { ["Mcp-Name"] = name }).exited)
    end)

    it("refuses an unknown version, and says which ones it knows", function()
      local request = modern("tools/list", nil, { ["MCP-Protocol-Version"] = "2030-01-01" }, { [META .. "protocolVersion"] = "2030-01-01" })
      assert.equal(400, request.exited)
      assert.equal(-32022, answer(request).error.code)
      assert.equal(MODERN, answer(request).error.data.supported[1])
    end)

    it("refuses a request that does not describe itself", function()
      for _, meta in ipairs({ { [META .. "protocolVersion"] = MODERN }, { [META .. "clientCapabilities"] = {} } }) do
        assert.equal(-32602, answer(modern("tools/list", nil, nil, meta)).error.code)
      end
    end)
  end)

  describe("views", function()
    local VIEWED = setmetatable({ name = "list_orders", view = "data" }, { __index = GET_ORDER })
    local conf = prepare({ tools = { GET_ORDER, VIEWED } })
    local UI = "io.modelcontextprotocol/ui"

    it("are announced when a tool has one", function()
      assert.same({ tools = {} }, answer(legacy("initialize")).result.capabilities)
      for _, method in ipairs({ "initialize", "server/discover" }) do
        assert.same({ tools = {}, resources = {}, extensions = { [UI] = {} } },
          answer(legacy(method, nil, { conf = conf })).result.capabilities)
      end
    end)

    it("are linked to their tools", function()
      local listed = answer(legacy("tools/list", nil, { conf = conf })).result.tools
      assert.is_nil(listed[1]._meta)
      local uri = listed[2]._meta.ui.resourceUri
      assert.equal(uri, answer(legacy("resources/list", nil, { conf = conf })).result.resources[1].uri)

      local page = answer(legacy("resources/read", { uri = uri }, { conf = conf })).result.contents[1]
      assert.equal(uri, page.uri)
      assert.equal("text/html;profile=mcp-app", page.mimeType)
      assert.matches("^<!doctype html>", page.text)
      assert.same({ connectDomains = {}, resourceDomains = {} }, page._meta.ui.csp)
    end)

    it("are the only resources", function()
      assert.matches('"resourceTemplates":[]', legacy("resources/templates/list", nil, { conf = conf }).body(), 1, true)
      local missing = answer(legacy("resources/read", { uri = "ui://soaig/other" }, { conf = conf })).error
      assert.equal(-32602, missing.code)
      assert.equal("ui://soaig/other", missing.data.uri)
    end)

    it("are read with a header that names them", function()
      local request = modern("resources/read", { uri = "ui://soaig/data" }, { ["Mcp-Name"] = "ui://soaig/other" })
      assert.equal(-32020, answer(request).error.code)
    end)
  end)

  describe("tools", function()
    local function names(request)
      local list = {}
      for i, tool in ipairs(answer(request).result.tools) do
        list[i] = tool.name
      end
      return list
    end

    it("lists the enabled ones, once", function()
      local request = legacy("tools/list")
      assert.same({ "get_order", "create_order" }, names(request))
      assert.same({ readOnlyHint = true, idempotentHint = true }, answer(request).result.tools[1].annotations)
      assert.same(GET_ORDER.input_schema, answer(request).result.tools[1].inputSchema)
    end)

    it("hides the ones that the route does not serve", function()
      assert.same({ "create_order" }, names(legacy("tools/list", nil, { methods = { "POST" } })))
      assert.matches('"tools":[]', legacy("tools/list", nil, { methods = { "PUT" } }).body(), 1, true)
      local request = legacy("tools/call", { name = "get_order", arguments = { id = "1" } }, { methods = { "POST" } })
      assert.is_true(answer(request).result.isError)
    end)

    it("sends the request that the call stands for", function()
      local request = legacy("tools/call", { name = "get_order", arguments = { id = "a b" } }, {
        headers = { ["Accept-Encoding"] = "gzip", ["Content-Type"] = "application/json", ["Mcp-Name"] = "get_order", ["X-Mine"] = "1" },
      })
      assert.is_nil(request.exited)
      assert.equal("/orders/a%20b", request.ctx.soaig.path)
      assert.equal(ngx.HTTP_GET, request.req.get_method())
      assert.equal("", request.req.get_body_data())
      request.request_headers["Content-Length"] = nil
      assert.same({ Accept = "application/json, */*;q=0.5", ["X-Mine"] = "1" }, request.request_headers)
    end)

    it("sends the body and the headers", function()
      local request = legacy("tools/call", { name = "create_order", arguments = { reference = "r1", body = { lines = cjson.empty_array } } })
      assert.equal('{"lines":[]}', request.req.get_body_data())
      assert.equal("application/json", request.request_headers["Content-Type"])
      assert.equal("r1", request.request_headers["X-Reference"])
    end)

    it("refuses unknown tools and unreadable arguments", function()
      for _, params in ipairs({ { name = "delete_order" }, {}, { name = "get_order", arguments = cjson.empty_array } }) do
        assert.equal(-32602, answer(legacy("tools/call", params)).error.code)
      end
    end)

    it("tells the model what is wrong with its arguments", function()
      local result = answer(legacy("tools/call", { name = "get_order" })).result
      assert.is_true(result.isError)
      assert.equal("Missing argument: id", result.content[1].text)
    end)
  end)

  describe("answers", function()
    local JSON = { ["content-type"] = "application/json" }

    local function call(options)
      local conf = prepare(options)
      return legacy("tools/call", { name = "get_order", arguments = { id = "42" } }, { conf = conf }), conf
    end

    it("become the result of the tool", function()
      local request, conf = call()
      request.header["Set-Cookie"], request.header["Content-Length"] = "a=b", 12
      local result = respond(request, conf, 200, JSON, { '{"id"', ":42}", "" })
      assert.same({ { type = "text", text = '{"id":42}' } }, result.content)
      assert.is_false(result.isError)
      assert.same({ ["Content-Type"] = "application/json" }, request.header)
    end)

    it("report the errors of the API", function()
      local request, conf = call()
      local result = respond(request, conf, 404, JSON, { '{"error":"no order"}' })
      assert.is_true(result.isError)
      assert.equal('The API answered with the status 404.\n{"error":"no order"}', result.content[1].text)
      assert.equal(200, request.status)
    end)

    it("may be empty", function()
      local request, conf = call()
      local result = respond(request, conf, 204, {}, { "" })
      assert.is_false(result.isError)
      assert.matches("204", result.content[1].text)
    end)

    it("must be text", function()
      for _, headers in ipairs({ { ["content-type"] = "application/pdf" }, { ["content-encoding"] = "br" } }) do
        local request, conf = call()
        assert.matches("not text", respond(request, conf, 200, headers, { "%PDF" }).content[1].text)
      end
    end)

    it("are always valid UTF-8", function()
      local request, conf = call()
      assert.equal("caf?", respond(request, conf, 200, {}, { "caf\233" }).content[1].text)
      request, conf = call()
      assert.equal("café", respond(request, conf, 200, {}, { "café" }).content[1].text)
    end)

    it("have a maximum size", function()
      local request, conf = call({ max_response_size = 4 })
      local result = respond(request, conf, 200, JSON, { "123", "456", "7" })
      assert.is_true(result.isError)
      assert.matches("too large", result.content[1].text)
    end)

    it("are counted by tool", function()
      local metrics = require "soaig.metrics"
      for _, status in ipairs({ 200, 500 }) do
        local request, conf = call()
        respond(request, conf, status, JSON, { "{}" })
        mcp.log()
      end
      metrics.flush()
      for _, result in ipairs({ "success", "error" }) do
        local labels = 'workspace="default",route="orders",tool="get_order",result="' .. result .. '"'
        assert.equal(1, ngx.shared.soaig_metrics:get("soaig_mcp_tool_calls_total{" .. labels .. "}"))
      end
    end)
  end)
end)
