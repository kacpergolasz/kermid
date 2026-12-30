# Third-party material

kermid is MIT licensed (see [LICENSE](LICENSE)), with the exception below.

## pyairios register layouts (Apache-2.0)

[pyairios](https://github.com/scabrero/pyairios) by Samuel Cabrero and contributors,
version 1.1.0, is licensed under the [Apache License 2.0](LICENSES/Apache-2.0.txt).

These files contain register layouts taken from pyairios. They were **changed**:
converted from Python to kermid's CSV format, renamed and annotated, and in places
extended with our own observations. They stay under Apache-2.0.

- `kermid/configs/_common.csv`
- `kermid/configs/airios/brdg-02em23.csv`
- `kermid/configs/airios/brdg-02r13.csv`
- `kermid/configs/climarad/vmd-07rps13.csv`
- `kermid/configs/siber/vmd-02rps78.csv`
- `kermid/configs/siber/vmn-05lm02.csv`

The Kermi (Vasco) D275 ventilation unit map (`kermid/configs/vasco/vmd-17rps01.csv`)
was worked out independently by comparing registers with the vendor app.

kermid is not affiliated with or endorsed by Airios, Kermi, Vasco, Siber or ClimaRad.
Those names are trademarks of their owners and are used only to say what kermid works with.
