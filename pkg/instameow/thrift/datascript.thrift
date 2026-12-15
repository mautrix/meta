namespace go datascript

union Value {
  1: i32 int32_value,
  2: i64 int64_value,
  3: binary string_value,
  4: double double_value,
  5: i8 register_value,
  6: binary json_value,
}

struct Op {
  1: i8 code,
  2: list<Value> arguments,
}

struct Block {
  1: list<Op> ops,
}

struct Program {
  1: binary header,
  2: list<Block> blocks,
}
