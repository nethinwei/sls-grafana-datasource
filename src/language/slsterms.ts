export const keywords: readonly string[] = [
  'SELECT', 'FROM', 'AS', 'DISTINCT', 'GROUP', 'WHERE', 'BY', 'HAVING', 'ORDER', 'LIMIT',
  'OR', 'AND', 'IN', 'NOT', 'BETWEEN', 'LIKE', 'IS', 'ASC', 'DESC', 'SUBSTRING',
  'CASE', 'WHEN', 'THEN', 'ELSE', 'END', 'JOIN', 'INNER', 'LEFT', 'RIGHT', 'OUTER', 'ON', 'UNION',
];

export const operators: readonly string[] = [
  // Logical / Set / Join / Predicates / Pivoting / Merging (excluding terms already in keywords)
  'ALL', 'ANY', 'SOME',
  'EXCEPT', 'INTERSECT',
  'APPLY', 'CROSS', 'FULL',
  'CONTAINS', 'FREETEXT', 'NULL',
  'PIVOT', 'UNPIVOT', 'MATCHED',
];

export const functions: readonly string[] = [
  // Aggregate
  'arbitrary', 'avg', 'checksum', 'COUNT', 'count_if', 'geometric_mean',
  'max_by', 'min_by', 'max', 'min', 'sum', 'bitwise_and_agg', 'bitwise_or_agg',
  // Map
  'histogram', 'map_agg', 'multimap_agg', 'cardinality', 'element_at', 'map',
  'map_from_entries', 'map_entries', 'map_concat', 'map_filter',
  'transform_keys', 'transform_values', 'map_keys', 'map_values', 'map_zip_with',
  // Approximate
  'approx_distinct', 'approx_percentile', 'numeric_histogram',
  // Statistical
  'corr', 'covar_pop', 'covar_samp', 'regr_intercept', 'regr_slope',
  'stddev', 'stddev_samp', 'stddev_pop', 'variance', 'var_samp', 'var_pop',
  // Math
  'abs', 'cbrt', 'ceiling', 'cosine_similarity', 'degrees', 'e', 'exp', 'floor',
  'from_base', 'ln', 'log2', 'log10', 'log', 'pi', 'pow', 'radians', 'rand', 'random',
  'round', 'sqrt', 'to_base', 'truncate', 'acos', 'asin', 'atan', 'atan2', 'cos', 'sin',
  'cosh', 'tan', 'tanh', 'infinity', 'is_infinity', 'is_finity', 'is_nan',
  // String
  'chr', 'length', 'levenshtein_distance', 'lpad', 'rpad', 'ltrim', 'replace', 'reverse',
  'rtrim', 'split', 'split_part', 'split_to_map', 'position', 'strpos', 'substr', 'trim',
  'upper', 'concat', 'hamming_distance',
  // Date & time
  'current_date', 'current_time', 'current_timestamp', 'current_timezone',
  'from_iso8601_timestamp', 'from_iso8601_date', 'from_unixtime', 'localtime',
  'localtimestamp', 'now', 'to_unixtime', 'date_trunc', 'date_format', 'date_parse',
  'date_add', 'date_diff', 'time_series',
  // URL
  'url_extract_fragment', 'url_extract_host', 'url_extract_parameter', 'url_extract_path',
  'url_extract_port', 'url_extract_protocol', 'url_extract_query', 'url_encode', 'url_decode',
  // Regex
  'regexp_extract_all', 'regexp_extract', 'regexp_like', 'regexp_replace', 'regexp_split',
  // JSON
  'json_parse', 'json_format', 'json_array_contains', 'json_array_get', 'json_array_length',
  'json_extract', 'json_extract_scalar', 'json_size',
  // Cast
  'cast', 'try_cast',
  // IP geo
  'ip_to_domain', 'ip_to_country', 'ip_to_province', 'ip_to_city',
  'ip_to_geo', 'ip_to_city_geo', 'ip_to_provider', 'ip_to_country_code',
  // Comparison & ML
  'compare',
  'ts_smooth_simple', 'ts_smooth_fir', 'ts_smooth_iir', 'ts_period_detect',
  'ts_cp_detect', 'ts_breakout_detect', 'ts_predicate_simple', 'ts_predicate_ar',
  'ts_predicate_arma', 'ts_predicate_arima', 'ts_regression_predict', 'ts_decompose',
  'ts_density_cluster', 'ts_hierarchical_cluster', 'ts_similar_instance',
  'pattern_stat', 'pattern_diff', 'ts_find_peaks',
  // PromQL
  'promql_query', 'promql_query_range', 'promql_labels', 'promql_label_values', 'promql_series',
];
