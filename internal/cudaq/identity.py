"""Read the active CUDA context identity without selecting another device."""


def quell_gpu_identity():
    import ctypes
    import sys
    try:
        driver = ctypes.CDLL('nvcuda.dll' if sys.platform == 'win32' else 'libcuda.so.1')
        if driver.cuInit(0) != 0:
            return ''
        device = ctypes.c_int()
        if driver.cuCtxGetDevice(ctypes.byref(device)) != 0:
            return ''
        name = ctypes.create_string_buffer(256)
        if driver.cuDeviceGetName(name, len(name), device.value) != 0:
            return ''
        identity = name.value.decode('utf-8', errors='replace') + ' (CUDA device ' + str(device.value) + ')'
        uuid = ctypes.create_string_buffer(16)
        if driver.cuDeviceGetUuid(uuid, device.value) == 0:
            identity += ' uuid=' + uuid.raw.hex()
        return identity
    except (OSError, AttributeError):
        return ''
