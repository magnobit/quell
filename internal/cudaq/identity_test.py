"""Hardware-independent tests of metadata handling, without GPU execution."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('identity', Path(__file__).with_name('identity.py'))
identity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(identity)


class Driver:
    def cuInit(self, flags):
        return 0

    def cuCtxGetDevice(self, device):
        device._obj.value = 1
        return 0

    def cuDeviceGetName(self, buffer, size, device):
        buffer.value = b'fixture device'
        return 0

    def cuDeviceGetUuid(self, buffer, device):
        buffer.raw = bytes([1]) * 16
        return 0


class MetadataTests(unittest.TestCase):
    def test_missing_driver_stays_unknown(self):
        with patch('ctypes.CDLL', side_effect=OSError('unavailable')):
            self.assertEqual(identity.quell_gpu_identity(), '')

    def test_active_context_metadata(self):
        with patch('ctypes.CDLL', return_value=Driver()):
            self.assertEqual(identity.quell_gpu_identity(), 'fixture device (CUDA device 1) uuid=' + '01' * 16)


if __name__ == '__main__':
    unittest.main()
