local cjson = require "cjson.safe"
local tool_acl = require "plugins.tool-acl.handler"

describe("tool-acl", function()
  after_each(helpers.reset)

  local ALICE = { id = "c1", name = "alice", groups = { "support" } }
  local BOB = { id = "c2", name = "bob" }

  -- The defaults are those of schema.json, which the control plane fills in.
  local conf = tool_acl.prepare({
    path = "/mcp",
    everyone = { "get_status" },
    rules = {
      { groups = { "sales", "support" }, tools = { "get_*", "create_order" } },
      { consumers = { "bob" }, tools = { "*" } },
    },
  })

  local function send(body, options)
    options = options or {}
    options.method, options.body, options.path = options.method or "POST", body, options.path or "/orders/mcp"
    options.prefix_length, options.max_body_size = 7, 10 ^ 7
    options.var = { http_content_length = #body }
    local request = helpers.context(options)
    tool_acl.access(conf)
    return request
  end

  local function call(name, consumer)
    return send(cjson.encode({ jsonrpc = "2.0", id = 7, method = "tools/call", params = { name = name } }), { consumer = consumer })
  end

  --- Plays an answer of the plugin mcp to tools/list, in two parts.
  local function list(answer, consumer, id)
    local request = send('{"jsonrpc":"2.0","id":' .. (id or 7) .. ',"method":"tools/list"}', { consumer = consumer })
    assert.is_nil(request.exited)
    request.header["Content-Length"] = #answer
    tool_acl.header_filter()
    assert.is_nil(request.header["Content-Length"])
    request.arg = { answer:sub(1, 20), false }
    tool_acl.body_filter(conf)
    assert.is_nil(request.arg[1])
    request.arg = { answer:sub(21), true }
    tool_acl.body_filter(conf)
    return request.arg[1]
  end

  local TOOLS = '{"id":7,"jsonrpc":"2.0","result":{"tools":[{"inputSchema":{"properties":{},"required":[]},"name":"get_order"},'
    .. '{"name":"get_status"},{"name":"drop_all"}],"ttlMs":60000}}'

  it("lets each consumer call its tools", function()
    for name, allowed in pairs({
      get_status = { true, true, true },
      get_order = { false, true, true },
      create_order = { false, true, true },
      create_orders = { false, false, true },
      drop_all = { false, false, true },
    }) do
      for i, consumer in ipairs({ false, ALICE, BOB }) do
        local request = call(name, consumer or nil)
        assert.equal(allowed[i], request.exited == nil, name .. " " .. i)
      end
    end
  end)

  it("answers as if a refused tool did not exist, and tells the logs", function()
    local request = call("drop_all", ALICE)
    assert.equal(200, request.exited)
    assert.same({ jsonrpc = "2.0", id = 7, error = { code = -32602, message = "Unknown tool: drop_all" } }, cjson.decode(request.body()))
    assert.same({ refused_tool = "drop_all" }, request.ctx.soaig.annotations)
  end)

  it("refuses a call whose tool has no valid name", function()
    for _, params in ipairs({ '{"name":5}', '{"name":"a b"}', "[]", '"get_status"', "null" }) do
      local request = send('{"id":1,"method":"tools/call","params":' .. params .. "}", { consumer = ALICE })
      assert.equal(200, request.exited)
      assert.is_nil(request.ctx.soaig.annotations)
    end
  end)

  it("refuses the messages that it cannot read", function()
    for _, body in ipairs({ "{", '"tools/call"', '[{"method":"tools/call","params":{"name":"drop_all"}}]', '{"method":5}',
      '{"method":"ping","x":"' .. ("x"):rep(1048576) .. '"}' }) do
      assert.equal(400, send(body, { consumer = BOB }).exited)
    end
  end)

  it("leaves the rest of the protocol to the plugin mcp", function()
    assert.is_nil(send('{"id":1,"method":"initialize"}').exited)
    assert.is_nil(send("", {}).exited)
    assert.is_nil(send("", { method = "GET" }).exited)
    -- A notification has no answer to change.
    local request = send('{"method":"tools/list"}')
    request.header["Content-Length"], request.arg = 0, { "", true }
    tool_acl.header_filter()
    tool_acl.body_filter(conf)
    assert.equal(0, request.header["Content-Length"])
    assert.equal("", request.arg[1])
  end)

  it("refuses the direct calls to the API", function()
    for _, path in ipairs({ "/orders", "/orders/42", "/orders/mcp/x" }) do
      assert.equal(403, send("{}", { path = path, consumer = BOB }).exited)
    end
  end)

  it("lists the tools of each consumer, always in the same way", function()
    assert.equal('{"id":7,"jsonrpc":"2.0","result":{"tools":[{"name":"get_status"}],"ttlMs":60000}}', list(TOOLS))
    assert.equal((TOOLS:gsub(',{"name":"drop_all"}', "")), list(TOOLS, ALICE))
    assert.equal(TOOLS, list(TOOLS, BOB))
    assert.equal('{"result":{"tools":[]}}', list('{"result":{"tools":[{"name":"drop_all"},5]}}', ALICE))
  end)

  it("shows an error, and hides a list that it cannot read", function()
    local refusal = '{"error":{"code":-32020,"message":"The header does not match."}}'
    assert.equal(refusal, list(refusal, ALICE))
    for _, answer in ipairs({ 'data: {"result":{"tools":[]}}', '{"result":{"other":[]}}', '{"result":"drop_all, get_status"}' }) do
      local message = cjson.decode(list(answer, ALICE, '"a"'))
      assert.same({ "a", -32603 }, { message.id, message.error.code })
    end
  end)
end)
