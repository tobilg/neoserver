"""Regenerate independent expected values with offline PROJ 9.9.0 CLI."""
import json
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1] / "fixtures" / "projections"
os.environ["PROJ_NETWORK"] = "OFF"


def write(name, data):
    (ROOT / f"{name}.json").write_text(json.dumps(data, indent=2) + "\n")


def project(source, code, points, operation=None):
    if operation:
        # Fixed inverse OSGB36 to WGS 84 (6) from projinfo, or deliberately
        # omit datum transformation to catch a silent ballpark fallback.
        helmert = """+step +proj=push +v_3 +step +proj=cart +ellps=WGS84
          +step +inv +proj=helmert +x=446.448 +y=-125.157 +z=542.06 +rx=0.15
          +ry=0.247 +rz=0.842 +s=-20.489 +convention=position_vector
          +step +inv +proj=cart +ellps=airy +step +proj=pop +v_3"""
        args = f"""cct -d 9 -z 0 -t 0 +proj=pipeline +step +proj=unitconvert
          +xy_in=deg +xy_out=rad {helmert if operation == 'helmert6' else ''}
          +step +proj=tmerc +lat_0=49 +lon_0=-2 +k=0.9996012717
          +x_0=400000 +y_0=-100000 +ellps=airy""".split()
    else:
        # Both geographic sources use latitude first. Fixtures store XY.
        args = ["cs2cs", "-r", "-f", "%.9f", f"EPSG:{source}", f"EPSG:{code}"]
    data = "".join(f"{x} {y}\n" for x, y in points)
    lines = subprocess.check_output(args, input=data, text=True).splitlines()
    result = [list(map(float, line.split()[:2])) for line in lines]
    assert len(result) == len(points)
    return [xy[::-1] if code in (3035, 4326, 4258) else xy for xy in result]


italy = [(9, 45), (7.4, 44), (11.4, 46)]
uk = [(-0.1, 51.5), (-4.2, 55.8), (1.3, 52.6)]
cases = []
for code, points, op in [
    (7791, italy, None), (25832, italy, None),
    (2154, [(3, 46.5), (-4, 48), (7, 44)], None),
    (3035, [(10, 52), (-9, 39), (25, 65)], None),
    (27700, uk, "helmert6"), (27700, uk, "ballpark"),
    (4326, italy, None), (3857, [(9, 45), (-179, -80), (179, 80)], None),
    (4258, italy, None), (2263, [(-74, 40.7), (-74.2, 40.6), (-72, 41)], None),
]:
    # Test the New York projection in its own datum. Optional NAD83 grids
    # can change which WGS 84 transformation PROJ selects even offline.
    source = 4269 if code == 2263 else 4326
    cases.append(dict(source_srid=source, srid=code, operation=op or "offline", input=points,
                      xy=project(source, code, points, op), swap_xy=code in (3035, 4326, 4258),
                      tolerance=1e-8 if code in (4326, 4258) else 0.01,
                      inverse_tolerance_degrees=2e-7))

tiles = []
for name, code, left, top in [
    ("Italy7791", 7791, 400000, 5100000), ("France2154", 2154, 600000, 6700000)
]:
    levels = []
    for level, cell in [(0, 1000), (2, 250)]:
        levels.append(dict(id=str(level), scaleDenominator=cell / 0.00028,
                           cellSize=cell, cornerOfOrigin="topLeft", pointOfOrigin=[left, top],
                           tileWidth=256, tileHeight=256, matrixWidth=2**level, matrixHeight=2**level))
    write(name, dict(id=name, title=f"Synthetic {name}", crs=f"http://www.opengis.net/def/crs/EPSG/0/{code}",
                     orderedAxes=["E", "N"], tileMatrices=levels))
    tiles.append(dict(grid=name, matrix="2", row=1, column=1,
                      bbox=[left + 64000, top - 128000, left + 128000, top - 64000],
                      first_pixel_center=[left + 64125, top - 64125]))

write("controls", dict(provenance="Offline PROJ 9.9.0 CLI, testing/projections/controls.py",
                       cases=cases, tiles=tiles, bbox=[8.99, 44.99, 9.01, 45.01],
                       feature_ids=[1, 2, 3], raster=dict(nearest_at_pixel_center_4_8=[4, 8, 12],
                                                         bilinear_at_pixel_center_4_5_8_5=[4.5, 8.5, 13],
                                                         nodata=[255, 255, 255])))
