import plistlib
from pathlib import Path
import tempfile
import unittest
import zipfile

from ipa import package


class PackageTests(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.app = Path(root.name) / "Nook.app"
        self.app.mkdir()
        (self.app / "Nook").write_bytes(b"synthetic executable")
        (self.app / "Nook").chmod(0o755)
        self.info = dict(CFBundleIdentifier="org.nookonaut.nook01", CFBundleExecutable="Nook",
                         CFBundlePackageType="APPL", DTPlatformName="iphoneos",
                         CFBundleSupportedPlatforms=["iPhoneOS"], CFBundleShortVersionString="0.1.0",
                         CFBundleVersion="42")

    def build(self, tag=""):
        (self.app / "Info.plist").write_bytes(plistlib.dumps(self.info))
        return package(self.app, self.app.parent / "dist", "42", "a"*40, "1", tag)

    def test_payload(self):
        result = self.build("ios-v0.1.0")
        self.assertEqual(result.name, "Nookonaut-0.1.0-42.1-aaaaaaaa-unsigned.ipa")
        with zipfile.ZipFile(result) as archive:
            self.assertEqual(archive.namelist(), ["Payload/Nook.app/Info.plist", "Payload/Nook.app/Nook"])
            self.assertTrue((archive.getinfo("Payload/Nook.app/Nook").external_attr >> 16) & 0o111)

    def test_simulator(self):
        self.info["CFBundleSupportedPlatforms"] = ["iPhoneSimulator"]
        self.assertRaises(ValueError, self.build)

    def test_version_mismatch(self):
        self.assertRaises(ValueError, self.build, "ios-v1.0.0")
        self.info["CFBundleVersion"] = "1"
        self.assertRaises(ValueError, self.build)

    def test_missing_executable(self):
        (self.app / "Nook").chmod(0o644)
        self.assertRaises(ValueError, self.build)

    def test_provisioning(self):
        (self.app / "embedded.mobileprovision").touch()
        self.assertRaises(ValueError, self.build)


if __name__ == "__main__":
    unittest.main()
