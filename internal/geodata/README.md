# 离线地址索引和地图来源

## 数据与署名

[IP Geolocation by DB-IP](https://db-ip.com)。地址索引中的国家或地区及省级分区来自 [DB-IP IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite)，依据 [Creative Commons Attribution 4.0 International](https://creativecommons.org/licenses/by/4.0/) 使用和改编。使用结果的网页保留[提供方要求的署名及链接](https://db-ip.com/db/lite.php)。主索引省略城市、邮编、经纬度和时区，连续同类区间合并，内地省级标签采用两字母代码。DB-IP 没有为本项目或派生结果背书。库与实际位置可能不同。

自治系统号来源为 [IPtoASN](https://iptoasn.com/)，原始条款为 [Open Data Commons Public Domain Dedication and License 1.0](https://opendatacommons.org/licenses/pddl/1-0/)。主索引仅保留 ASN 编号和 IP 区间，展示索引另存网络名称。地域与 ASN 分别筛选，ASN 覆盖可能跨区域。

原始表取自 [sapics/ip-location-db 的公开再分发](https://github.com/sapics/ip-location-db/tree/3d58ec6a6d9ce765dc7bb017f8e5d655232f4c3a)。仓库快照说明来源和格式。[发布元数据](https://api.github.com/repos/sapics/ip-location-db/releases/tags/latest)中的 latest 可移动，请以表中资产 ID 和 SHA-256 固定本次输入。保存离线副本以便上游替换后重建。以下是资产创建时间，不能据此推断每个网段最后被核验的时间。

| 原始文件 | 创建时间 UTC | 资产 ID | SHA-256 |
| --- | --- | --- | --- |
| dbip-city-ipv4.csv.gz | 2026-12-01 10:46:51 | 816973309 | `d7420a58a685067028aea93614d99c5d1f3fc3b18538d556142f3e1898f8e325` |
| dbip-city-ipv6.csv.gz | 2026-12-01 10:46:51 | 816973255 | `b37caaac7e2f52f4e8dd97ce1d69fb827826f5c9c548d9bd2b31476e5507b898` |
| iptoasn-asn.csv | 2026-12-24 01:50:46 | 931684616 | `b3c35fa567c527c61d2bfaf841d847d3ccb65dc61d2ba71d1bf63216c1658996` |

离线索引 `regions.hx.gz` 版本为 2026-12-24，压缩文件 4,964,409 字节，展开 15,486,642 字节。SHA-256 为 `ce56b1e033cc0f1a291d4e8b5beea7c5fd894dfef716a725bd7531c63f5a57f4`。四个分区依次包含 362,652 条 IPv4 地理记录、348,260 条 IPv6 地理记录、489,850 条 IPv4 ASN 记录及 156,156 条 IPv6 ASN 记录。条目表示分类开始地址，未覆盖区间显式标记未知，数量不代表实际终端数或归类成功率。

可选展示索引 `detail.hx.gz` 由同一批固定原始表生成，SHA-256 为 `a4eaec980e12277af0df07c0bfb937b6f70224a00ee51977d3f9e03b76e6aa9a`，压缩后 1,600,430 字节。对 CN、HK、MO、TW 的 IPv4 和 IPv6 记录提取 4,923 个不同城市标签，按连续区间合并，另存 87,274 个 AS 的名称。数量描述原始数据内容，不代表实际城市总数、覆盖率或准确率。AS 名称为 IPtoASN 标记的简写，可能指托管商、骨干网络或路由发布者。展示查询按需加载，主库摘要不匹配时不使用此展示层。更换内置版本时须同步重建、验证并更新两份摘要。

地图使用 [Natural Earth 5.1.2](https://github.com/nvkelso/natural-earth-vector/releases/tag/v5.1.2) 的 [1:10m 一级行政分区](https://github.com/nvkelso/natural-earth-vector/blob/f1890d9f152c896d250a77557a5751a93d494776/geojson/ne_10m_admin_1_states_provinces.geojson)，[公开领域](https://www.naturalearthdata.com/about/terms-of-use/)。原始 GeoJSON SHA-256 为 `22d0e3ad85eb3e27f17cabf8ba2d50e554fbc27a87796ff891d958185da62fb5`。取与库内 31 个省级编码对应的区域，投影、简化并省略极小图形，生成 74,577 字节的[离线矢量示意图](../dashboard/assets/province-vectors.js)，SHA-256 为 `1a7722556c79429c1fed10d5f71fee4bff15400ce22b7bce9b7b01347e6eb36f`。地图仅用于统计示意，不能作为标准行政区划、测绘、边界或坐标依据。页面不会向地图供应方发出请求。

## 重建

将已核验的三个表放在离线工作目录，可选 `--download` 仅用于在有权限的联网构建环境取回脚本中固定摘要的公开表。控制器、Node 和访客不需要访问下载站。不同压缩器版本可能生成字节不同的 gzip 文件，复核原始摘要和解压结果后方可签发新摘要。

```sh
python3 -B scripts/build_geodata.py --input /offline/geo --output /offline/regions.hx.gz
python3 -B scripts/build_geo_detail.py /offline/geo /offline/detail.hx.gz
python3 -B scripts/build_province_map.py --source /offline/geo/ne-states.geojson --output /offline/province-vectors.js
GOMAXPROCS=2 go test -p 2 ./internal/geodata
```

后续版本应独立核验三份原表、数据授权、字段语义和发布日期，准备外部 JSON 对象，键为原始文件名，值为对应 SHA-256。通过 `--version YYYY-MM-DD --hashes /offline/checks.json` 指定版本和摘要。禁止用不能追溯来源的数据替换。若授权或署名发生变化，先修改产品和文档，再进行数据更新。生成后在独立可信渠道发布完整索引的 SHA-256。核对方法、控制器观测更新和回退见[来源分析](../../docs/next-geography.md)，入站筛选的单独授权见[受控插件](../../docs/next-plugins.md)。

## 访问控制的运营商预设

开发版以同一份固定摘要的 IPtoASN CSV 生成 [运营商 ASN 范围](../access/operators.json)。表中只保存预设编号、显示名称与 ASN 的连续闭区间。映射依据快照中的机构和网络标签筛选，覆盖常用网络。集团下属公司、转售、国际网络或跨运营商路由可能造成缺漏或误判。可直接指定 ASN 做更精确的筛选。此映射不用于判断实际用户身份。

```sh
python3 -B scripts/build_access_operators.py /offline/geo/iptoasn-asn.csv
go test ./internal/access ./internal/geodata
```

更新前复核 [生成器](../../scripts/build_access_operators.py) 的来源摘要、匹配条件和新增或移除的 ASN。节点对使用运营商条件的规则组一并核对映射版本。


## 线路地图的地区标注点

[地区标注点](labels.json)取自 [Natural Earth 的公开领域数据](https://www.naturalearthdata.com/about/terms-of-use/)。重建请取[固定修订的 1:10m 数据目录](https://github.com/nvkelso/natural-earth-vector/tree/ca96624a56bd078437bca8184e78163e5039ad19/10m_cultural)中的 `ne_10m_admin_0_countries.dbf` 和 `ne_10m_admin_1_states_provinces.dbf`，去掉文件名的 `ne_10m_` 前缀放入同一离线目录。执行 `python3 -B scripts/build_map_labels.py /offline/labels`。脚本先按固定 SHA-256 校验输入，再从表中提取地区代码与示意经纬度。控制器与浏览器运行时都不需要下载这两份表。

生成文件含 270 个标注点。定位先按 IP 匹配当前离线地址库的地区代码，再选对应标注点，缺少省级数据时回退到国家或地区。专用、保留或无法识别的地址不会被指派默认坐标。这些点用于解释大致分布，不能代表个人、机房或设备的实际位置。
