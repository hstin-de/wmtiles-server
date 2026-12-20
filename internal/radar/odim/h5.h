#ifndef RADAR_H5_H
#define RADAR_H5_H

#include <hdf5.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

static inline int64_t radar_h5_open(const void *buf, size_t len) {
    hid_t fid = -1;
    H5E_BEGIN_TRY {
        hid_t fapl = H5Pcreate(H5P_FILE_ACCESS);
        if (fapl >= 0) {
            if (H5Pset_fapl_core(fapl, 1 << 20, 0) >= 0 &&
                H5Pset_file_image(fapl, (void *)buf, len) >= 0)
                fid = H5Fopen("composite", H5F_ACC_RDONLY, fapl);
            H5Pclose(fapl);
        }
    } H5E_END_TRY
    return fid < 0 ? -1 : (int64_t)fid;
}

static inline void radar_h5_close(int64_t fid) { H5Fclose((hid_t)fid); }

static inline int radar_h5_single(hid_t attr) {
    hid_t s = H5Aget_space(attr);
    int one = s >= 0 && H5Sget_simple_extent_npoints(s) == 1;
    if (s >= 0) H5Sclose(s);
    return one;
}

static inline int radar_h5_attr_f64(int64_t fid, const char *obj, const char *name, double *out) {
    int rc = -1;
    H5E_BEGIN_TRY {
        hid_t a = H5Aopen_by_name((hid_t)fid, obj, name, H5P_DEFAULT, H5P_DEFAULT);
        if (a >= 0) {
            if (radar_h5_single(a) && H5Aread(a, H5T_NATIVE_DOUBLE, out) >= 0) rc = 0;
            H5Aclose(a);
        }
    } H5E_END_TRY
    return rc;
}

static inline int radar_h5_attr_str(int64_t fid, const char *obj, const char *name, char *out, size_t cap) {
    int rc = -1;
    out[0] = '\0';
    H5E_BEGIN_TRY {
        hid_t a = H5Aopen_by_name((hid_t)fid, obj, name, H5P_DEFAULT, H5P_DEFAULT);
        if (a >= 0) {
            hid_t t = H5Aget_type(a);
            if (t >= 0 && H5Tget_class(t) == H5T_STRING && radar_h5_single(a)) {
                if (H5Tis_variable_str(t) > 0) {
                    char *v = NULL;
                    hid_t m = H5Tcopy(H5T_C_S1);
                    H5Tset_size(m, H5T_VARIABLE);
                    if (H5Aread(a, m, &v) >= 0 && v != NULL) {
                        strncpy(out, v, cap - 1);
                        out[cap - 1] = '\0';
                        free(v);
                        rc = 0;
                    }
                    H5Tclose(m);
                } else {
                    size_t n = H5Tget_size(t);
                    char *f = calloc(n + 1, 1);
                    if (f != NULL && H5Aread(a, t, f) >= 0) {
                        strncpy(out, f, cap - 1);
                        out[cap - 1] = '\0';
                        rc = 0;
                    }
                    free(f);
                }
            }
            if (t >= 0) H5Tclose(t);
            H5Aclose(a);
        }
    } H5E_END_TRY
    return rc;
}

static inline int radar_h5_shape(int64_t fid, const char *path, int64_t *rows, int64_t *cols) {
    int rc = -1;
    H5E_BEGIN_TRY {
        hid_t d = H5Dopen2((hid_t)fid, path, H5P_DEFAULT);
        if (d >= 0) {
            hid_t s = H5Dget_space(d);
            hsize_t dims[2];
            if (s >= 0 && H5Sget_simple_extent_ndims(s) == 2 &&
                H5Sget_simple_extent_dims(s, dims, NULL) == 2) {
                *rows = (int64_t)dims[0];
                *cols = (int64_t)dims[1];
                rc = 0;
            }
            if (s >= 0) H5Sclose(s);
            H5Dclose(d);
        }
    } H5E_END_TRY
    return rc;
}

static inline int radar_h5_read_f32(int64_t fid, const char *path, float *out) {
    int rc = -1;
    H5E_BEGIN_TRY {
        hid_t d = H5Dopen2((hid_t)fid, path, H5P_DEFAULT);
        if (d >= 0) {
            if (H5Dread(d, H5T_NATIVE_FLOAT, H5S_ALL, H5S_ALL, H5P_DEFAULT, out) >= 0) rc = 0;
            H5Dclose(d);
        }
    } H5E_END_TRY
    return rc;
}

#endif
