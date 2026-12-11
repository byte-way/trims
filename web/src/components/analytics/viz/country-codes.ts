/**
 * Maps common country names (as returned by the backend) to ISO 3166-1 alpha-2
 * codes (uppercase). Used by the geo map to match countries in the TopoJSON.
 */
const NAME_TO_CODE: Record<string, string> = {
  "United States": "US",
  "United Kingdom": "GB",
  Germany: "DE",
  France: "FR",
  Canada: "CA",
  Australia: "AU",
  Japan: "JP",
  India: "IN",
  Brazil: "BR",
  Singapore: "SG",
  Netherlands: "NL",
  Spain: "ES",
  Italy: "IT",
  Mexico: "MX",
  "United Arab Emirates": "AE",
  China: "CN",
  Russia: "RU",
  "South Korea": "KR",
  Sweden: "SE",
  Norway: "NO",
  Denmark: "DK",
  Finland: "FI",
  Poland: "PL",
  Belgium: "BE",
  Switzerland: "CH",
  Austria: "AT",
  Ireland: "IE",
  Portugal: "PT",
  Greece: "GR",
  Turkey: "TR",
  Israel: "IL",
  "South Africa": "ZA",
  Argentina: "AR",
  Chile: "CL",
  Colombia: "CO",
  Indonesia: "ID",
  Thailand: "TH",
  Vietnam: "VN",
  Philippines: "PH",
  Malaysia: "MY",
  "New Zealand": "NZ",
  "Saudi Arabia": "SA",
  Egypt: "EG",
  Pakistan: "PK",
  Bangladesh: "BD",
  Nigeria: "NG",
  Kenya: "KE",
  Ukraine: "UA",
  Romania: "RO",
  "Czech Republic": "CZ",
  Hungary: "HU",
  Peru: "PE",
  Taiwan: "TW",
  "Hong Kong": "HK",
  Iran: "IR",
  Iraq: "IQ",
  Morocco: "MA",
  Algeria: "DZ",
  Tunisia: "TN",
  Ghana: "GH",
  Ethiopia: "ET",
  Tanzania: "TZ",
  Uganda: "UG",
  Croatia: "HR",
  Serbia: "RS",
  Bulgaria: "BG",
  Slovakia: "SK",
  Slovenia: "SI",
  Lithuania: "LT",
  Latvia: "LV",
  Estonia: "EE",
  Iceland: "IS",
  Luxembourg: "LU",
  Malta: "MT",
  Cyprus: "CY",
  Georgia: "GE",
  Armenia: "AM",
  Azerbaijan: "AZ",
  Kazakhstan: "KZ",
  Uzbekistan: "UZ",
  Nepal: "NP",
  "Sri Lanka": "LK",
  Myanmar: "MM",
  Cambodia: "KH",
  Laos: "LA",
  Mongolia: "MN",
  "Costa Rica": "CR",
  Panama: "PA",
  Ecuador: "EC",
  Bolivia: "BO",
  Paraguay: "PY",
  Uruguay: "UY",
  Venezuela: "VE",
  "Dominican Republic": "DO",
  Guatemala: "GT",
  Honduras: "HN",
  "El Salvador": "SV",
  Nicaragua: "NI",
  Cuba: "CU",
  Jamaica: "JM",
  "Puerto Rico": "PR",
  "Trinidad and Tobago": "TT",
  Bahrain: "BH",
  Qatar: "QA",
  Kuwait: "KW",
  Oman: "OM",
  Jordan: "JO",
  Lebanon: "LB",
  Libya: "LY",
  Sudan: "SD",
  Senegal: "SN",
  "Ivory Coast": "CI",
  Cameroon: "CM",
  "Democratic Republic of the Congo": "CD",
  Angola: "AO",
  Mozambique: "MZ",
  Zimbabwe: "ZW",
  Zambia: "ZM",
  Botswana: "BW",
  Namibia: "NA",
  Madagascar: "MG",
  Rwanda: "RW",
};

/**
 * Resolves a country name or code to an uppercase ISO 3166-1 alpha-2 code.
 * Falls back to the first 2 characters uppercased if no match is found.
 */
export function resolveCountryCode(nameOrCode?: string): string {
  if (!nameOrCode) return "";
  const trimmed = nameOrCode.trim();
  // Already a 2-letter code?
  if (trimmed.length === 2) return trimmed.toUpperCase();
  // Already a 3-letter code? Try common ones
  if (trimmed.length === 3) {
    const a3 = ISO3_TO_ISO2[trimmed.toUpperCase()];
    if (a3) return a3;
  }
  // Lookup by name
  const found = NAME_TO_CODE[trimmed];
  if (found) return found;
  // Case-insensitive search
  const lower = trimmed.toLowerCase();
  for (const [name, code] of Object.entries(NAME_TO_CODE)) {
    if (name.toLowerCase() === lower) return code;
  }
  // Unknown: no code. The old last resort took the first two letters, so an
  // unlisted "Netherlands" became NE (Niger) and showed Niger's flag. Callers
  // already handle "" (CountryFlag falls back to a plain badge).
  return "";
}

/** Reverse lookup: given a country name (from TopoJSON), find the matching
 *  name as the backend might return it. Handles common mismatches like
 *  "United States of America" vs "United States". */
export function normalizeCountryName(topoName: string): string {
  const aliases: Record<string, string> = {
    "united states of america": "United States",
    "usa": "United States",
    "u.s.a.": "United States",
    "russian federation": "Russia",
    "korea, republic of": "South Korea",
    "republic of korea": "South Korea",
    "korea": "South Korea",
    "south korea": "South Korea",
    "dem. rep. korea": "North Korea",
    "north korea": "North Korea",
    "czech rep.": "Czech Republic",
    "czechia": "Czech Republic",
    "côte d'ivoire": "Ivory Coast",
    "viet nam": "Vietnam",
    "lao pdr": "Laos",
    "myanmar": "Myanmar",
    "burma": "Myanmar",
    "iran (islamic republic of)": "Iran",
    "iran, islamic rep.": "Iran",
    "syrian arab republic": "Syria",
    "venezuela (bolivarian republic of)": "Venezuela",
    "bolivia (plurinational state of)": "Bolivia",
    "tanzania, united republic of": "Tanzania",
    "congo, dem. rep.": "Democratic Republic of the Congo",
    "dem. rep. congo": "Democratic Republic of the Congo",
    "s. sudan": "South Sudan",
    "central african rep.": "Central African Republic",
    "eq. guinea": "Equatorial Guinea",
    "w. sahara": "Western Sahara",
    "falkland is.": "Falkland Islands",
    "fr. s. antarctic lands": "French Southern Territories",
    "solomon is.": "Solomon Islands",
    "bosnia and herz.": "Bosnia and Herzegovina",
    "n. cyprus": "Northern Cyprus",
    "somaliland": "Somalia",
    "taiwan": "Taiwan",
    "hong kong": "Hong Kong",
    "macau": "Macau",
    "dominican rep.": "Dominican Republic",
    "eswatini": "Eswatini",
    "timor-leste": "East Timor",
    "papua new guinea": "Papua New Guinea",
  };
  const lower = topoName.toLowerCase().trim();
  return aliases[lower] ?? topoName;
}

// Common ISO 3166-1 alpha-3 to alpha-2 mappings
const ISO3_TO_ISO2: Record<string, string> = {
  USA: "US", GBR: "GB", DEU: "DE", FRA: "FR", CAN: "CA", AUS: "AU",
  JPN: "JP", IND: "IN", BRA: "BR", SGP: "SG", NLD: "NL", ESP: "ES",
  ITA: "IT", MEX: "MX", ARE: "AE", CHN: "CN", RUS: "RU", KOR: "KR",
  SWE: "SE", NOR: "NO", DNK: "DK", FIN: "FI", POL: "PL", BEL: "BE",
  CHE: "CH", AUT: "AT", IRL: "IE", PRT: "PT", GRC: "GR", TUR: "TR",
  ISR: "IL", ZAF: "ZA", ARG: "AR", CHL: "CL", COL: "CO", IDN: "ID",
  THA: "TH", VNM: "VN", PHL: "PH", MYS: "MY", NZL: "NZ", SAU: "SA",
  EGY: "EG", PAK: "PK", BGD: "BD", NGA: "NG", KEN: "KE", UKR: "UA",
  ROU: "RO", CZE: "CZ", HUN: "HU", PER: "PE", TWN: "TW", HKG: "HK",
  IRN: "IR", IRQ: "IQ", MAR: "MA", DZA: "DZ", TUN: "TN", GHA: "GH",
};
