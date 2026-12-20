import glob
import io
import os
import sys
import tarfile
import time
from datetime import datetime, timezone

import h5py
import numpy as np
import zstandard
from pysteps import motion, nowcasts, utils
from pysteps.xarray_helpers import convert_input_to_xarray_dataset
from scipy.ndimage import convolve

LEADS = 24
HISTORY = 24
INPUTS = 3
ZR_A, ZR_B = 200.0, 1.6
RAIN_THRESHOLD = 0.1
DBR_ZERO = -15.0
MEMBERS = 20
WORKERS = int(os.environ.get("WORKERS", os.cpu_count() or 1))
PREFIX, SUFFIX = "composite_wn_", ".tar.zst"


def starts(files):
    every, first = 6, 8
    while first < HISTORY - 1:
        first += every
    stamps = [os.path.basename(f)[len(PREFIX) : -len(SUFFIX)] for f in files]
    times = [datetime.strptime(s, "%Y%m%d_%H%M") for s in stamps]
    for i in range(first, len(files) - LEADS, every):
        window = range(i + 1 - HISTORY, i + LEADS + 1)
        if all(
            (times[j] - times[i]).total_seconds() == 300 * (j - i)
            and os.path.getsize(files[j]) > 0
            for j in window
        ):
            yield i, stamps[i]


def read(path, stamp):
    raw = zstandard.ZstdDecompressor().decompressobj().decompress(open(path, "rb").read())
    member = tarfile.open(fileobj=io.BytesIO(raw)).extractfile(f"{PREFIX}{stamp}_000-hd5")
    with h5py.File(io.BytesIO(member.read()), "r") as f:
        what = dict(f["dataset1/data1/what"].attrs)
        data = f["dataset1/data1/data"][:]
        projdef = f["where"].attrs["projdef"].decode()
    dbz = np.maximum(data.astype(np.float32) * np.float32(what["gain"]) + np.float32(what["offset"]), 0)
    dbz[data == what["undetect"]] = 0
    dbz[data == what["nodata"]] = np.nan
    return dbz, projdef


def despeckle(dbz):
    wet = dbz >= 5
    neighbours = convolve(wet.astype(np.uint8), np.ones((3, 3), np.uint8), mode="constant") - wet
    alone = wet & (neighbours <= 1)
    alone[[0, -1], :] = False
    alone[:, [0, -1]] = False
    dbz[alone] = 0


def dataset(dbz, projdef, start):
    ny, nx = dbz.shape[1:]
    metadata = {
        "projection": projdef,
        "x1": 0.0, "x2": nx * 1000.0, "y1": 0.0, "y2": ny * 1000.0,
        "xpixelsize": 1000.0, "ypixelsize": 1000.0,
        "yorigin": "upper", "cartesian_unit": "m", "institution": "DWD",
        "unit": "dBZ", "transform": "dB", "threshold": 0.0, "zerovalue": 0.0,
        "accutime": 5.0, "zr_a": ZR_A, "zr_b": ZR_B,
    }
    ds = convert_input_to_xarray_dataset(np.nan_to_num(dbz.astype(np.float64), nan=0.0), None, metadata, start, 300)
    return utils.to_rainrate(ds)


def dbz_of_dbr(dbr):
    out = (10 * np.log10(ZR_A) + ZR_B * dbr).astype(np.float32)
    out[dbr < 10 * np.log10(RAIN_THRESHOLD)] = 0
    return out


def dbz_of_rate(rate):
    with np.errstate(divide="ignore"):
        return dbz_of_dbr(10 * np.log10(rate))


def extrapolation(rate, dbr):
    out = nowcasts.get_method("extrapolation")(dbr.isel(time=[-1]), LEADS)
    return {"extrapolation": [dbz_of_dbr(f) for f in out[out.attrs["precip_var"]].values]}


def sprog(rate, dbr):
    out = nowcasts.get_method("sprog")(
        dbr, LEADS, n_cascade_levels=6, precip_thr=10 * np.log10(RAIN_THRESHOLD),
        ar_order=2, probmatching_method="mean", num_workers=WORKERS,
    )
    return {"sprog": [dbz_of_dbr(f) for f in out[out.attrs["precip_var"]].values]}


def steps(rate, dbr):
    means, medians = [], []

    def lead(members):
        with np.errstate(over="ignore"):
            rates = np.where(members < 10 * np.log10(RAIN_THRESHOLD), 0, 10 ** (members / 10))
        means.append(dbz_of_rate(rates.mean(axis=0)))
        medians.append(dbz_of_dbr(np.median(members, axis=0)))

    nowcasts.get_method("steps")(
        dbr, LEADS, n_ens_members=MEMBERS, n_cascade_levels=6,
        precip_thr=10 * np.log10(RAIN_THRESHOLD), kmperpixel=1.0, timestep=5,
        noise_method="nonparametric", vel_pert_method="bps", mask_method="incremental",
        seed=24, num_workers=WORKERS, callback=lead, return_output=False,
    )
    return {"steps": means, "steps-median": medians}


def linda(rate, dbr):
    out = nowcasts.get_method("linda")(
        rate, LEADS, add_perturbations=False, kmperpixel=1.0, timestep=5,
        num_workers=WORKERS,
    )
    return {"linda": [dbz_of_rate(f) for f in out[out.attrs["precip_var"]].values]}


METHODS = {
    "extrapolation": (extrapolation, ["extrapolation"]),
    "sprog": (sprog, ["sprog"]),
    "steps": (steps, ["steps", "steps-median"]),
    "linda": (linda, ["linda"]),
}


def write(path, field):
    with open(path + ".part", "wb") as f:
        f.write(zstandard.ZstdCompressor(level=3).compress(np.ascontiguousarray(field, "<f4").tobytes()))
    os.rename(path + ".part", path)


def main():
    src, dst = sys.argv[1], sys.argv[2]
    methods = sys.argv[3:] or list(METHODS)
    os.makedirs(dst, exist_ok=True)
    files = sorted(glob.glob(os.path.join(src, PREFIX + "*" + SUFFIX)))
    for i, stamp in starts(files):
        path = lambda m, k: os.path.join(dst, f"{m}-{stamp}-{5 * k:03d}.zst")
        todo = [
            m for m in methods
            if not all(os.path.exists(path(name, k)) for name in METHODS[m][1] for k in range(1, LEADS + 1))
        ]
        if not todo:
            continue
        frames = []
        for j in range(i + 1 - INPUTS, i + 1):
            s = os.path.basename(files[j])[len(PREFIX) : -len(SUFFIX)]
            dbz, projdef = read(files[j], s)
            despeckle(dbz)
            frames.append(dbz)
        frames = np.stack(frames)
        outside = np.isnan(frames[-1])
        start = datetime.strptime(stamp, "%Y%m%d_%H%M").replace(tzinfo=timezone.utc)
        rate = dataset(frames, projdef, start)
        dbr = motion.get_method("LK")(utils.dB_transform(rate, threshold=RAIN_THRESHOLD, zerovalue=DBR_ZERO))
        rate = rate.assign(velocity_x=dbr.velocity_x, velocity_y=dbr.velocity_y)
        for m in todo:
            began = time.time()
            for name, fields in METHODS[m][0](rate, dbr).items():
                if len(fields) != LEADS:
                    sys.exit(f"{name} {stamp}: {len(fields)} lead times, not {LEADS}")
                for k, field in enumerate(fields, 1):
                    field = np.where(np.isnan(field), 0, field)
                    field[outside] = np.nan
                    write(path(name, k), field)
            print(f"{stamp} {m} {time.time() - began:.1f} s", flush=True)


if __name__ == "__main__":
    main()
