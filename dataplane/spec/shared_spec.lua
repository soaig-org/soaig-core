local shared = require "soaig.shared"

describe("shared work", function()
  it("runs once for the requests that need it together", function()
    local owner, calls = {}, 0
    local function work(result)
      calls = calls + 1
      ngx.sleep(0.01)
      owner.result = result
    end
    local other = ngx.thread.spawn(function()
      shared.run(owner, work, "first")
      return owner.result
    end)
    shared.run(owner, work, "second")
    assert.equal("first", owner.result)
    assert.same({ true, "first" }, { ngx.thread.wait(other) })
    assert.equal(1, calls)

    shared.run(owner, work, "third")
    assert.equal("third", owner.result)
  end)

  it("does not mix two owners", function()
    local calls = 0
    local function work()
      calls = calls + 1
      ngx.sleep(0.01)
    end
    local other = ngx.thread.spawn(function() shared.run({}, work) end)
    shared.run({}, work)
    ngx.thread.wait(other)
    assert.equal(2, calls)
  end)

  it("frees the others after an error", function()
    local owner = {}
    local first = ngx.thread.spawn(function()
      return pcall(shared.run, owner, function()
        ngx.sleep(0.01)
        error("boom", 0)
      end)
    end)
    shared.run(owner, error)
    assert.same({ true, false, "boom" }, { ngx.thread.wait(first) })
    assert.has_error(function() shared.run(owner, error, "again") end, "again")
  end)
end)
