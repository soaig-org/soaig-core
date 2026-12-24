local cjson = require "cjson.safe"

describe("data-mapper", function()
  local plugin = require "plugins.data-mapper.handler"
  local soaig = require "soaig"
  local real_request = soaig.http.request
  local answer, sent

  before_each(function()
    answer, sent = { status = 200, body = '{"b":1}' }, nil
    soaig.http.request = function(_, options)
      sent = options
      if type(answer) == "string" then
        return nil, answer
      end
      return answer
    end
  end)

  after_each(function()
    soaig.http.request = real_request
    helpers.reset()
  end)

  local function access(conf, options)
    options = options or {}
    options.var = { http_content_length = options.body and tostring(#options.body) }
    conf.max_body_size, conf.timeout = conf.max_body_size or 100, 500
    local request = helpers.context(options)
    plugin.access(conf)
    return request
  end

  local function code(request)
    return request.exited, cjson.decode(request.body()).error.code
  end

  local RENAME = { filter = "{b: .a}" }

  it("starts the engine when a configuration uses it", function()
    local started = stub(soaig, "start_engine", "/tmp/mapper.sock")
    assert.same({ timeout = 1, socket = "/tmp/mapper.sock" }, plugin.prepare({ timeout = 1 }))
    assert.stub(started).was_called_with(plugin)
    started:revert()
  end)

  describe("request", function()
    it("changes the body", function()
      local request = access({ request = RENAME }, { body = '{"a":1}', headers = { ["Content-Type"] = "text/plain" } })
      assert.equal('{b: .a}{"a":1}', sent.body)
      assert.equal(7, sent.headers["Soaig-Filter-Size"])
      assert.is_true(math.abs(sent.headers["Soaig-Deadline"] - ngx.now() * 1000 - 500) < 1000)
      assert.equal('{"b":1}', ngx.req.get_body_data())
      assert.equal("application/json", request.request_headers["Content-Type"])
      assert.is_nil(request.ctx.soaig.held)
      assert.is_nil(request.exited)
    end)

    it("lets a request without body pass", function()
      assert.is_nil(access({ request = RENAME }).exited)
      assert.is_nil(sent)
    end)

    it("never sends what it could not change", function()
      for _, case in ipairs({
        { { status = 400, body = "expected value" }, 400, "invalid_json" },
        { { status = 422, body = "no result" }, 422, "mapping_failed" },
        { { status = 500, body = "line 1" }, 503, "mapping_unavailable" },
        { "closed", 503, "mapping_unavailable" },
      }) do
        answer = case[1]
        local request = access({ request = RENAME }, { body = "{}" })
        assert.same({ case[2], case[3] }, { code(request) })
        assert.equal(1, #request.logs)
      end
      assert.same({ 413, "request_too_large" }, { code(access({ request = RENAME, max_body_size = 1 }, { body = "{}" })) })
    end)
  end)

  describe("response", function()
    local function change(response)
      local request = access({ response = RENAME })
      request.ctx.soaig.held.changes[1](response)
      return request
    end

    it("changes the answer of a service that succeeds", function()
      local response = { status = 201, body = '{"a":1}', headers = { ["Content-Type"] = "text/plain", ETag = "1", ["X-A"] = "1" } }
      assert.is_nil(change(response).exited)
      assert.same({ status = 201, body = '{"b":1}', headers = { ["Content-Type"] = "application/json", ["X-A"] = "1" } }, response)
    end)

    it("leaves alone the errors and the empty answers", function()
      for _, response in ipairs({ { status = 404, body = "{}" }, { status = 204, body = "" }, { status = 304, body = "" } }) do
        assert.is_nil(change(response).exited)
        assert.is_nil(sent)
      end
    end)

    it("never sends what it could not change", function()
      for _, case in ipairs({ { 400, 502, "mapping_failed" }, { 422, 502, "mapping_failed" }, { 500, 503, "mapping_unavailable" } }) do
        answer = { status = case[1], body = "" }
        assert.same({ case[2], case[3] }, { code(change({ status = 200, body = "{", headers = {} })) })
      end
    end)
  end)
end)
