Name: arka-migration-agent
Version: 1.0.0
Release: 1
Summary: File fixture for the Arka Nexus migration test
License: Apache-2.0
BuildArch: noarch

%description
A small real RPM with no runtime dependencies for the Arka migration test.

%install
install -d "%{buildroot}/usr/share/arka-migration"
echo "Arka Nexus migration fixture" > "%{buildroot}/usr/share/arka-migration/fixture.txt"

%files
/usr/share/arka-migration/fixture.txt
