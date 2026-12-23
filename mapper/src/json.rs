use jaq_json::{Num, Val};
use serde::{
    Serialize, Serializer,
    ser::{Error, SerializeMap},
};

/// Reads one document. serde_json is stricter than the reader of jaq, which accepts
/// comments and NaN, and it refuses a document with more than 128 levels, on which jaq
/// would crash.
pub fn read(text: &[u8]) -> Result<Val, String> {
    serde_json::from_slice(text).map_err(|error| error.to_string())
}

/// Writes a value, or tells why it is not JSON: a filter can make objects whose keys are
/// numbers, for instance.
pub fn write(value: &Val) -> Result<Vec<u8>, String> {
    serde_json::to_vec(&Json(value)).map_err(|error| error.to_string())
}

/// The same, on several lines.
pub fn write_pretty(value: &Val) -> Result<String, String> {
    serde_json::to_string_pretty(&Json(value)).map_err(|error| error.to_string())
}

struct Json<'a>(&'a Val);

impl Serialize for Json<'_> {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        match self.0 {
            Val::Null => serializer.serialize_unit(),
            Val::Bool(value) => serializer.serialize_bool(*value),
            Val::Num(Num::Int(value)) => serializer.serialize_i64(*value as i64),
            Val::Num(Num::BigInt(value)) if value.to_string().parse::<i128>().is_ok() => {
                serializer.serialize_i128(value.to_string().parse().unwrap_or_default())
            }
            // JSON has neither NaN nor infinity: serde_json writes null, as jq does.
            Val::Num(number) => serializer.serialize_f64(number.to_string().parse().unwrap_or(f64::NAN)),
            Val::TStr(text) => serializer.serialize_str(&String::from_utf8_lossy(text)),
            Val::BStr(_) => Err(S::Error::custom("the result holds bytes, which JSON does not have")),
            Val::Arr(items) => serializer.collect_seq(items.iter().map(Json)),
            Val::Obj(fields) => {
                let mut map = serializer.serialize_map(Some(fields.len()))?;
                for (key, value) in fields.iter() {
                    let Val::TStr(key) = key else {
                        return Err(S::Error::custom("the result has a key that is not a text"));
                    };
                    map.serialize_entry(&String::from_utf8_lossy(key), &Json(value))?;
                }
                map.end()
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{read, write, write_pretty};

    #[test]
    fn keeps_a_document() {
        for text in [
            r#"{"z":1,"a":[null,true,-2,1.5,"é\n\"/"],"b":{}}"#,
            "9223372036854775807",
            "18446744073709551615",
            "\"\"",
            "[]",
            // Money keeps its value, if not its last zero.
            "49.9",
        ] {
            assert_eq!(write(&read(text.as_bytes()).unwrap()).unwrap(), text.as_bytes());
        }
        assert_eq!(write_pretty(&read(b"[1]").unwrap()).unwrap(), "[\n  1\n]");
    }

    #[test]
    fn rounds_what_is_beyond_the_integers_of_machines() {
        assert_eq!(write(&read(b"100000000000000000001").unwrap()).unwrap(), b"1e+20");
    }

    #[test]
    fn refuses_what_is_not_json() {
        let deep = "[".repeat(1_000_000);
        for text in ["", "{", "[1,]", "{} {}", "NaN", "# comment\n1", "{\"a\":1", "\"\u{1}\"", &deep] {
            assert!(read(text.as_bytes()).is_err(), "{}", &text[..text.len().min(20)]);
        }
        assert!(read(b"\"\xff\"").is_err());
    }
}
