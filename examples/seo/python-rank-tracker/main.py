import csv

from web2api import Web2API

target_domain = "go.dev"
keywords = ["golang tutorial", "go programming language", "golang documentation"]
output_file = "rank_tracking_output.csv"


def matches(domain: str | None, target: str) -> bool:
    if not domain:
        return False
    domain = domain.lower().removeprefix("www.")
    return domain == target or domain.endswith(f".{target}")


# Self-hosted only: start the local server with `web2api serve`, then run this example.
#   with Web2API(api_key="<YOUR_API_TOKEN>") as client:
with Web2API(base_url="https://radar.ydsdoa.cn") as client:
    rows = []
    for keyword in keywords:
        response = client.search(engine="google", text=keyword, region="US", limit=20)
        hit = next((r for r in response.results if matches(r.domain, target_domain)), None)
        rows.append(
            {
                "keyword": keyword,
                "rank": hit.rank if hit else "not in top 20",
                "url": hit.url if hit else "",
            }
        )
        print(f'"{keyword}": {rows[-1]["rank"]}')

with open(output_file, "w", newline="", encoding="utf-8") as handle:
    writer = csv.DictWriter(handle, fieldnames=["keyword", "rank", "url"])
    writer.writeheader()
    writer.writerows(rows)

print(f"\nSaved rankings for {target_domain} to {output_file}")
