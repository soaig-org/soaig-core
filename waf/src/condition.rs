use std::net::IpAddr;

use regex::Regex;
use serde::Deserialize;
use zentinel_modsec::{parser::VariableSpec, variables::VariableResolver};

use crate::{engine::describe, field::Field, pattern};

/// What a rule of the administrator asks of a field: one of the values is enough.
#[derive(Clone, Debug, Deserialize, Eq, Hash, PartialEq)]
pub struct Condition {
    pub field: String,
    pub operator: Operator,
    pub values: Vec<String>,
    /// The condition is then true when no value is found, and so when the field is absent.
    #[serde(default)]
    pub not: bool,
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, Hash, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum Operator {
    Equals,
    Contains,
    StartsWith,
    EndsWith,
    Matches,
    /// Reads the address of the client, whatever the field.
    InRange,
}

/// A condition that is ready to use.
pub struct CompiledCondition {
    field: String,
    test: Test,
    not: bool,
}

enum Test {
    Client(Vec<Range>),
    Values(VariableSpec, Matcher),
}

enum Matcher {
    Texts(fn(&str, &str) -> bool, Vec<String>),
    Patterns(Vec<Regex>),
}

impl CompiledCondition {
    pub fn compile(condition: &Condition) -> Result<Self, String> {
        let texts = |compare| Ok(Matcher::Texts(compare, condition.values.clone()));
        let matcher = match condition.operator {
            Operator::Equals => texts(|value, text| value == text),
            Operator::Contains => texts(|value, text| value.contains(text)),
            Operator::StartsWith => texts(|value, text| value.starts_with(text)),
            Operator::EndsWith => texts(|value, text| value.ends_with(text)),
            Operator::Matches => compile_all(&condition.values, pattern::compile).map(Matcher::Patterns),
            Operator::InRange => {
                let test = Test::Client(compile_all(&condition.values, Range::parse)?);
                return Ok(Self::new(condition, test));
            }
        }?;
        Ok(Self::new(condition, Test::Values(Field::parse(&condition.field)?.target(), matcher)))
    }

    fn new(condition: &Condition, test: Test) -> Self {
        Self { field: condition.field.clone(), test, not: condition.not }
    }

    /// The names of the fields that make the condition true, or nothing when it is false.
    pub fn find(&self, resolver: &VariableResolver, client: Option<IpAddr>) -> Option<Vec<String>> {
        let found = match &self.test {
            Test::Client(ranges) => {
                let inside = client.is_some_and(|client| ranges.iter().any(|range| range.contains(client)));
                Vec::from_iter(inside.then(|| self.field.clone()))
            }
            Test::Values(target, matcher) => {
                let values = resolver.resolve(target).into_iter();
                describe(values.filter(|(_, value)| matcher.accepts(value)).map(|(name, _)| name))
            }
        };
        match (found.is_empty(), self.not) {
            (true, true) => Some(vec![self.field.clone()]),
            (false, false) => Some(found),
            _ => None,
        }
    }
}

impl Matcher {
    fn accepts(&self, value: &str) -> bool {
        match self {
            Self::Texts(compare, texts) => texts.iter().any(|text| compare(value, text)),
            Self::Patterns(patterns) => patterns.iter().any(|pattern| pattern.is_match(value)),
        }
    }
}

fn compile_all<T>(values: &[String], compile: impl Fn(&str) -> Result<T, String>) -> Result<Vec<T>, String> {
    values.iter().map(|value| compile(value)).collect()
}

/// An address, or the ones that share its first bits.
struct Range {
    address: IpAddr,
    length: u32,
}

impl Range {
    fn parse(text: &str) -> Result<Self, String> {
        let invalid = || format!("{text:?} is not a range of addresses");
        let (address, length) = text.split_once('/').map_or((text, None), |(address, length)| (address, Some(length)));
        let address: IpAddr = address.parse().map_err(|_| invalid())?;
        let whole = if address.is_ipv4() { 32 } else { 128 };
        let length = length.map_or(Ok(whole), str::parse).map_err(|_| invalid())?;
        if length > whole { Err(invalid()) } else { Ok(Self { address, length }) }
    }

    fn contains(&self, client: IpAddr) -> bool {
        // A shift by the whole length, for the range /0, leaves nothing to compare.
        match (self.address, client.to_canonical()) {
            (IpAddr::V4(address), IpAddr::V4(client)) => {
                (address.to_bits() ^ client.to_bits()).checked_shr(32 - self.length).unwrap_or(0) == 0
            }
            (IpAddr::V6(address), IpAddr::V6(client)) => {
                (address.to_bits() ^ client.to_bits()).checked_shr(128 - self.length).unwrap_or(0) == 0
            }
            _ => false,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::Range;

    #[test]
    fn knows_the_addresses_of_a_range() {
        for (range, client, inside) in [
            ("10.0.0.0/8", "10.255.0.1", true),
            ("10.0.0.0/8", "11.0.0.1", false),
            ("10.1.2.3/8", "10.9.9.9", true),
            ("192.0.2.7", "192.0.2.7", true),
            ("192.0.2.7", "192.0.2.6", false),
            ("192.0.2.6/31", "192.0.2.7", true),
            ("0.0.0.0/0", "192.0.2.7", true),
            ("0.0.0.0/0", "2001:db8::1", false),
            ("10.0.0.0/8", "::ffff:10.0.0.1", true),
            ("2001:db8::/32", "2001:db8:1::1", true),
            ("2001:db8::/32", "2001:db9::1", false),
            ("::/0", "2001:db8::1", true),
        ] {
            assert_eq!(Range::parse(range).unwrap().contains(client.parse().unwrap()), inside, "{client} in {range}");
        }
        for text in ["", "a", "10.0.0.0/33", "10.0.0.0/", "10.0.0/8", "::/129"] {
            assert!(Range::parse(text).is_err(), "{text:?}");
        }
    }
}
