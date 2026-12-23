use std::{
    collections::HashMap,
    hash::Hash,
    sync::{Arc, OnceLock, RwLock},
};

type Slot<V> = Arc<OnceLock<Result<Arc<V>, String>>>;

/// What was compiled for the settings of a route, which come with each request.
pub struct Cache<K, V> {
    known: RwLock<HashMap<K, Slot<V>>>,
    capacity: usize,
}

impl<K: Eq + Hash + Clone, V> Cache<K, V> {
    pub fn new(capacity: usize) -> Self {
        Self { known: RwLock::default(), capacity }
    }

    /// The value of a key. Requests that need the same one wait for a single compilation.
    pub fn get(&self, key: &K, make: impl FnOnce() -> Result<V, String>) -> Result<Arc<V>, String> {
        self.slot(key).get_or_init(|| make().map(Arc::new)).clone()
    }

    fn slot(&self, key: &K) -> Slot<V> {
        if let Some(slot) = self.known.read().unwrap().get(key) {
            return slot.clone();
        }
        let mut known = self.known.write().unwrap();
        if known.len() >= self.capacity && !known.contains_key(key) {
            // The ones in use come back with the next requests.
            known.clear();
        }
        known.entry(key.clone()).or_default().clone()
    }
}

#[cfg(test)]
mod tests {
    use super::Cache;

    #[test]
    fn keeps_a_bounded_number_of_values() {
        let cache = Cache::new(2);
        let mut made = 0;
        for key in [1, 1, 2, 3, 1] {
            let value = cache.get(&key, || {
                made += 1;
                Ok(key * 10)
            });
            assert_eq!(*value.unwrap(), key * 10);
        }
        assert_eq!(made, 4);
        assert!(cache.known.read().unwrap().len() <= 2);
        assert_eq!(cache.get(&9, || Err("no".into())).unwrap_err(), "no");
    }
}
