local allocator = require "soaig.allocator"

describe("allocator", function()
  it("keeps a block in each group of seven, and frees the others", function()
    local blocks, sizes, taken = {}, {}, 0
    allocator.reserve({
      malloc = function(size)
        taken = taken + 1
        blocks[taken], sizes[size] = true, true
        return taken
      end,
      free = function(block)
        assert.is_true(blocks[block])
        blocks[block] = false
      end,
    })
    assert.same({ [17000] = true }, sizes)
    for first = 1, taken - 6 do
      local kept = 0
      for block = first, first + 6 do
        kept = kept + (blocks[block] and 1 or 0)
      end
      assert.is_true(kept == 1 or kept == 2)
    end
  end)

  it("uses the allocator of the system", function()
    assert.has_no.errors(function() allocator.reserve() end)
  end)
end)
