use mach_common::{
    config::MachConfig,
    machine::{load_machine, MachineState},
};
use std::{fs, path::PathBuf};
use uuid::Uuid;

const CONFIG: &str = include_str!("../../../tests/fixtures/rust-v0.15.0/config.yaml");
const USER: &str = include_str!("../../../tests/fixtures/rust-v0.15.0/machine.yaml");
const SYSTEM: &str = include_str!("../../../tests/fixtures/rust-v0.15.0/machine.json");

struct FixtureRoot(PathBuf);

impl Drop for FixtureRoot {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

#[test]
fn rust_port_metadata_fixtures() {
    let path = std::env::temp_dir().join(format!("mach-port-baseline-{}", Uuid::new_v4()));
    fs::create_dir(&path).unwrap();
    let root = FixtureRoot(path);
    fs::write(root.0.join("config.yaml"), CONFIG).unwrap();

    let user_dir = root.0.join("baseline-user");
    let system_dir = root.0.join("mach-system");
    fs::create_dir(&user_dir).unwrap();
    fs::create_dir(&system_dir).unwrap();
    fs::write(user_dir.join("machine.yaml"), USER).unwrap();
    fs::write(system_dir.join("machine.json"), SYSTEM).unwrap();

    let config = MachConfig::load_from_dir(&root.0).unwrap();
    let user = load_machine(&user_dir).unwrap();
    assert_eq!(config.default_machine.as_ref(), Some(&user.config.name));
    assert_eq!(config.default_memory_mib, user.config.memory_mb);
    assert_eq!(config.default_disk_gib, user.config.disk_gb);
    assert_eq!(user.state, MachineState::Stopped);
    assert!(!user.is_system());
    assert!(!config.docker.was_running);
    assert!(!config.k8s.was_running);

    let system = load_machine(&system_dir).unwrap();
    assert_eq!(config.system_memory_mib(), system.config.memory_mb);
    assert!(!system.config.is_system);
    assert!(system.is_system());
    assert!(system_dir.join("machine.yaml").is_file());
    assert!(!system_dir.join("machine.json").exists());
    assert_eq!(load_machine(&system_dir).unwrap().id, system.id);
}
